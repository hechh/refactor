package auth

import (
	"context"
	"crypto/subtle"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"platform-admin/framework/secure"
	"platform-admin/protobuf/pb"
)

type nonceKey struct{ session, nonce string }

// MemoryStore 在同一个锁内完成会话、轮换及重放状态的裁决。
type MemoryStore struct {
	mu           sync.Mutex
	cfg          StoreConfig
	users        map[string]*pb.UserModel
	usernames    map[string]string
	sessions     map[string]*pb.SessionModel
	refresh      map[[32]byte]*pb.RefreshTokenModel
	nonces       map[nonceKey]int64
	sessionClock int64
	nextPrune    int64
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore 创建与其他实例完全隔离的空状态。
func NewMemoryStore(cfg StoreConfig) *MemoryStore {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &MemoryStore{cfg: cfg, users: make(map[string]*pb.UserModel), usernames: make(map[string]string),
		sessions: make(map[string]*pb.SessionModel), refresh: make(map[[32]byte]*pb.RefreshTokenModel), nonces: make(map[nonceKey]int64)}
}

// CreateUser 以区分大小写的用户名索引保证创建原子性。
func (m *MemoryStore) CreateUser(ctx context.Context, user *pb.UserModel) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || user.GetUserId() == "" || user.GetUsername() == "" {
		return secure.ErrStoreUnavailable
	}
	if _, ok := m.usernames[user.GetUsername()]; ok {
		return ErrUsernameTaken
	}
	if _, ok := m.users[user.GetUserId()]; ok {
		return secure.ErrStoreUnavailable
	}
	m.users[user.GetUserId()] = proto.CloneOf(user)
	m.usernames[user.GetUsername()] = user.GetUserId()
	return nil
}

// FindUser 使用精确用户名索引查询账号，不返回内部可变对象。
func (m *MemoryStore) FindUser(ctx context.Context, username string) (*pb.UserModel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getUser(ctx, m.usernames[username])
}

// GetUser 按用户 ID 查询账号。
func (m *MemoryStore) GetUser(ctx context.Context, id string) (*pb.UserModel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getUser(ctx, id)
}

func (m *MemoryStore) getUser(ctx context.Context, id string) (*pb.UserModel, error) {
	if ctx.Err() != nil {
		return nil, secure.ErrStoreUnavailable
	}
	user := m.users[id]
	if user == nil {
		return nil, ErrUserMissing
	}
	return proto.CloneOf(user), nil
}

// CreateSession 同时提交首次登录会话和其首个刷新凭证。
func (m *MemoryStore) CreateSession(ctx context.Context, session *pb.SessionModel, refresh *pb.RefreshTokenModel) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || session.GetSessionId() == "" || len(refresh.GetTokenHash()) != 32 || len(session.GetHmacKey()) != 32 ||
		len(session.GetCookieSecretHash()) != 32 || refresh.GetGeneration() != 1 || refresh.GetSessionId() != session.GetSessionId() ||
		refresh.GetUserId() != session.GetUserId() || refresh.GetExpiresAt() > session.GetAbsoluteExpiresAt() ||
		session.GetIdleExpiresAt() > session.GetAbsoluteExpiresAt() {
		return secure.ErrStoreUnavailable
	}
	user := m.users[session.GetUserId()]
	if user == nil || user.GetStatus() != pb.UserStatus_USER_STATUS_ACTIVE {
		return secure.ErrSessionInvalid
	}
	hash := [32]byte(refresh.GetTokenHash())
	if m.sessions[session.GetSessionId()] != nil || m.refresh[hash] != nil {
		return secure.ErrStoreUnavailable
	}
	m.sessions[session.GetSessionId()] = proto.CloneOf(session)
	m.refresh[hash] = proto.CloneOf(refresh)
	return nil
}

// Resolve 校验唯一密值摘要并返回短期安全快照。
func (m *MemoryStore) Resolve(ctx context.Context, id string, digest [32]byte) (secure.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return secure.Session{}, secure.ErrStoreUnavailable
	}
	candidate := m.sessions[id]
	// 核对密值后才可清理会话，避免错误凭证改变服务端状态。
	if candidate == nil || subtle.ConstantTimeCompare(digest[:], candidate.GetCookieSecretHash()) != 1 {
		return secure.Session{}, secure.ErrSessionInvalid
	}
	now, err := m.sessionTime()
	if err != nil {
		return secure.Session{}, err
	}
	session, err := m.liveSession(id, "", now)
	if err != nil {
		return secure.Session{}, err
	}
	return snapshot(session), nil
}

// Admit 使用锁内时钟完成最终凭证检查和 nonce 占用，不回收失败业务的 nonce。
func (m *MemoryStore) Admit(ctx context.Context, admission secure.Admission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || m.cfg.NonceTTL <= 0 {
		return secure.ErrStoreUnavailable
	}
	now, err := m.sessionTime()
	if err != nil {
		return err
	}
	if now >= admission.Claims.ValidUntil.UnixMilli() {
		return secure.ErrAccessExpired
	}
	if admission.Claims.SessionID != admission.Credential.ID {
		return secure.ErrSessionInvalid
	}
	candidate := m.sessions[admission.Credential.ID]
	if candidate == nil || subtle.ConstantTimeCompare(admission.Credential.Digest[:], candidate.GetCookieSecretHash()) != 1 {
		return secure.ErrSessionInvalid
	}
	session, err := m.liveSession(admission.Credential.ID, admission.Claims.Subject, now)
	if err != nil {
		return err
	}
	ts := admission.Proof.TimestampMillis
	if ts < now-m.cfg.WindowPast.Milliseconds() || ts > now+m.cfg.WindowFuture.Milliseconds() {
		return secure.ErrRequestExpired
	}
	if now >= m.nextPrune {
		for key, expiry := range m.nonces {
			if expiry <= now {
				delete(m.nonces, key)
			}
		}
		m.nextPrune = now + m.cfg.NonceTTL.Milliseconds()
	}
	key := nonceKey{session.GetSessionId(), admission.Proof.Nonce}
	if m.nonces[key] > now {
		return secure.ErrReplay
	}
	m.nonces[key] = now + m.cfg.NonceTTL.Milliseconds()
	return nil
}

// Touch 只推进仍有效会话的成功活动时间，绝对截止固定。
func (m *MemoryStore) Touch(ctx context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return secure.ErrStoreUnavailable
	}
	now, err := m.sessionTime()
	if err != nil {
		return err
	}
	s, err := m.liveSession(id, "", now)
	if err != nil {
		return err
	}
	ms := uint64(min(now, at.UnixMilli()))
	if ms <= s.GetLastActivityAt() {
		return nil
	}
	s.LastActivityAt = ms
	s.IdleExpiresAt = max(s.GetIdleExpiresAt(), min(s.GetAbsoluteExpiresAt(), ms+uint64(m.cfg.IdleTTL.Milliseconds())))
	return nil
}

// RotateRefresh 在一次写入中标记旧令牌并建立后继；重放使当前会话进入终态。
func (m *MemoryStore) RotateRefresh(ctx context.Context, subject, id string, oldHash, newHash [32]byte, ttl time.Duration) (secure.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || ttl < time.Millisecond {
		return secure.Session{}, secure.ErrStoreUnavailable
	}
	now, err := m.sessionTime()
	if err != nil {
		return secure.Session{}, err
	}
	s, err := m.liveSession(id, subject, now)
	if err != nil {
		return secure.Session{}, err
	}
	old := m.refresh[oldHash]
	if old == nil || old.GetSessionId() != id || old.GetUserId() != subject {
		return secure.Session{}, ErrRefreshInvalid
	}
	if uint64(now) >= old.GetExpiresAt() {
		return secure.Session{}, ErrRefreshExpired
	}
	if old.RotatedAt != nil {
		end(s, now, pb.SessionEndReason_SESSION_END_REASON_REFRESH_REUSED)
		return secure.Session{}, ErrRefreshReused
	}
	if m.refresh[newHash] != nil {
		return secure.Session{}, secure.ErrStoreUnavailable
	}
	ms := uint64(now)
	old.RotatedAt = &ms
	m.refresh[newHash] = &pb.RefreshTokenModel{TokenHash: newHash[:], SessionId: id, UserId: subject, IssuedAt: ms,
		ExpiresAt: min(s.GetAbsoluteExpiresAt(), ms+uint64(ttl.Milliseconds())), Generation: old.GetGeneration() + 1}
	return snapshot(s), nil
}

// RevokeSession 终止目标会话；其他会话和用户记录不变。
func (m *MemoryStore) RevokeSession(ctx context.Context, subject, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return secure.ErrStoreUnavailable
	}
	now, err := m.sessionTime()
	if err != nil {
		return err
	}
	s, err := m.liveSession(id, subject, now)
	if err != nil {
		return err
	}
	end(s, now, pb.SessionEndReason_SESSION_END_REASON_LOGOUT)
	return nil
}

// sessionTime 必须持锁调用；时钟回拨时拒绝会话操作，不恢复已过期状态。
func (m *MemoryStore) sessionTime() (int64, error) {
	now := m.cfg.Now().UnixMilli()
	if now < m.sessionClock {
		return 0, secure.ErrStoreUnavailable
	}
	m.sessionClock = now
	return now, nil
}

// liveSession 必须持锁调用；过期或失去所属用户的会话不再参与准入。
func (m *MemoryStore) liveSession(id, subject string, now int64) (*pb.SessionModel, error) {
	s := m.sessions[id]
	if s == nil || subject != "" && s.GetUserId() != subject {
		return nil, secure.ErrSessionInvalid
	}
	if s.EndedAt != nil {
		return nil, secure.ErrSessionTerminated
	}
	if m.users[s.GetUserId()] == nil {
		delete(m.sessions, id)
		return nil, secure.ErrSessionTerminated
	}
	if uint64(now) >= s.GetIdleExpiresAt() || uint64(now) >= s.GetAbsoluteExpiresAt() {
		delete(m.sessions, id)
		return nil, secure.ErrSessionExpired
	}
	return s, nil
}

func end(s *pb.SessionModel, now int64, reason pb.SessionEndReason) {
	ms := uint64(now)
	s.EndedAt = &ms
	s.EndReason = reason
}

func snapshot(s *pb.SessionModel) secure.Session {
	return secure.Session{Subject: s.GetUserId(), ID: s.GetSessionId(), HMACKey: append([]byte(nil), s.GetHmacKey()...),
		IdleExpiresAt: time.UnixMilli(int64(s.GetIdleExpiresAt())), AbsoluteExpiresAt: time.UnixMilli(int64(s.GetAbsoluteExpiresAt()))}
}
