package bfftest

// 本文件通过实际已注册的 BFF v1 路由与生产 BFF v1 规范化/编解码适配器回放固定向量：
// 合成密钥、受控时钟、内存事务替身与飞书通讯录替身是唯一外部依赖，不连接数据库、Redis 或网络。
// 测试替身只替换外部 I/O；会话、刷新轮换、安全门、权限和审计保留被测模块的真实实现。

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/internal/module/admin"
	"platform-admin/protobuf/pb"
)

// bffKeyFixture 是测试数据中的合成密钥材料（base64url 无填充）。
type bffKeyFixture struct {
	ID              string `json:"id"`
	SecretBase64URL string `json:"secret_base64url"`
}

// bffVectorFixture 描述一条可复跑的请求或响应签名向量。
type bffVectorFixture struct {
	Name             string `json:"name"`
	Method           string `json:"method"`
	Path             string `json:"path"`
	Purpose          string `json:"purpose"`
	IssuedAt         int64  `json:"issued_at"`
	Nonce            string `json:"nonce"`
	Scope            string `json:"scope"`
	SigningKeyID     string `json:"signing_key_id"`
	Authorization    string `json:"authorization"`
	Plaintext        string `json:"plaintext"`
	EncryptionKeyID  string `json:"encryption_key_id"`
	EncryptionNonce  string `json:"encryption_nonce_base64url"`
	Ciphertext       string `json:"ciphertext_base64url"`
	RequestDigest    string `json:"request_digest"`
	Status           int    `json:"status"`
	CanonicalRequest string `json:"canonical_request"`
	CanonicalReply   string `json:"canonical_response"`
	Signature        string `json:"signature_base64url"`
}

// bffFixture 是 internal/module/admin/test/testdata/bff_v1.json 的结构。
type bffFixture struct {
	Version               string                      `json:"version"`
	Scope                 string                      `json:"scope"`
	ClockRFC3339          string                      `json:"clock_rfc3339"`
	RequestWindowSeconds  int                         `json:"request_window_seconds"`
	NonceRetentionSeconds int                         `json:"nonce_retention_seconds"`
	TenantKey             string                      `json:"tenant_key"`
	UnionID               string                      `json:"union_id"`
	LoginResultID         string                      `json:"login_result_id"`
	SigningKeys           []bffKeyFixture             `json:"signing_keys"`
	ActiveSigningKeyID    string                      `json:"active_signing_key_id"`
	EncryptionKeys        []bffKeyFixture             `json:"encryption_keys"`
	ActiveEncryptionKeyID string                      `json:"active_encryption_key_id"`
	Vectors               map[string]bffVectorFixture `json:"vectors"`
}

// loadBFFFixture 从测试包目录读取合成向量与参数。
func loadBFFFixture(t *testing.T) *bffFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "bff_v1.json"))
	if err != nil {
		t.Fatalf("读取 testdata/bff_v1.json 失败: %v", err)
	}
	var fixture bffFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("解析 testdata/bff_v1.json 失败: %v", err)
	}
	if fixture.Version != "bff-v1" || fixture.Scope != middleware.BFFV1Scope {
		t.Fatalf("fixture version/scope = (%q, %q); want (bff-v1, %q)", fixture.Version, fixture.Scope, middleware.BFFV1Scope)
	}
	return &fixture
}

// bffClock 是并发安全的受控时钟。
type bffClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回当前受控时间。
func (c *bffClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set 设置受控时间。
func (c *bffClock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// Advance 推进受控时间。
func (c *bffClock) Advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(duration)
}

// bffDirectory 是返回合成在职、超管与资料证据的飞书通讯录替身。
type bffDirectory struct {
	mu    sync.Mutex
	calls int
}

// LookupEmployee 回显可信租户与 union_id 并返回在职、超管资格与资料证据。
func (d *bffDirectory) LookupEmployee(
	_ context.Context,
	tenantKey, unionID string,
) (admin.DirectoryEvidence, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	name := "合成员工"
	avatar := "https://example.invalid/avatar"
	department := "合成部门"
	jobTitle := "合成岗位"
	return admin.DirectoryEvidence{
		TenantKey:  tenantKey,
		UnionID:    unionID,
		Employment: admin.EmploymentEvidence{Outcome: admin.EmploymentActive},
		SuperAdmin: admin.SuperAdminEvidence{Outcome: admin.SuperAdminEligible},
		Profile: admin.ProfileEvidence{
			Name: &name, AvatarURL: &avatar, Department: &department, JobTitle: &jobTitle,
		},
	}, nil
}

// bffProtector 是可逆的刷新重试结果保护替身，不接触外部密钥服务。
type bffProtector struct{}

// Seal 为刷新重试结果增加测试前缀并返回固定密钥标识。
func (bffProtector) Seal(_ context.Context, plaintext []byte) (string, []byte, error) {
	return "bff-protector-key", append([]byte("bff-sealed:"), plaintext...), nil
}

// Unseal 校验测试前缀后返回原始刷新重试材料。
func (bffProtector) Unseal(_ context.Context, keyID string, ciphertext []byte) ([]byte, error) {
	if keyID != "bff-protector-key" || !bytes.HasPrefix(ciphertext, []byte("bff-sealed:")) {
		return nil, errors.New("测试保护替身：刷新重试材料不可解封")
	}
	return append([]byte(nil), ciphertext[len("bff-sealed:"):]...), nil
}

// bffAlerts 记录会话安全告警的替身。
type bffAlerts struct {
	mu     sync.Mutex
	alerts []admin.SessionSecurityAlert
}

// RecordSessionAlert 记录告警副本。
func (a *bffAlerts) RecordSessionAlert(_ context.Context, alert admin.SessionSecurityAlert) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.alerts = append(a.alerts, alert)
}

// snapshot 返回告警副本。
func (a *bffAlerts) snapshot() []admin.SessionSecurityAlert {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]admin.SessionSecurityAlert(nil), a.alerts...)
}

// bffAllowAllLimiter 始终允许请求通过限流入口。
type bffAllowAllLimiter struct{}

// Allow 返回允许。
func (bffAllowAllLimiter) Allow(context.Context, string) (bool, error) { return true, nil }

// bffNonceBarrier 是进程内原子 Nonce 占用替身，同时返回可配置写端代次证据。
type bffNonceBarrier struct {
	mu         sync.Mutex
	clock      *bffClock
	entries    map[string]time.Time
	generation string
	attempts   int
	accepted   int
}

// Claim 原子检查未过期占用、记录到期时间并返回默认写端代次证据。
func (b *bffNonceBarrier) Claim(ctx context.Context, claim middleware.NonceClaim) (middleware.NonceReceipt, error) {
	if ctx == nil {
		return middleware.NonceReceipt{}, errors.New("Nonce 占用上下文为空")
	}
	if err := ctx.Err(); err != nil {
		return middleware.NonceReceipt{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.attempts++
	key := claim.Scope + "\x00" + claim.Nonce
	if expiresAt, exists := b.entries[key]; exists && expiresAt.After(b.clock.Now()) {
		return middleware.NonceReceipt{}, errors.New("Nonce 已被占用")
	}
	b.entries[key] = claim.ExpiresAt
	b.accepted++
	return middleware.NonceReceipt{
		Scope:            claim.Scope,
		Nonce:            claim.Nonce,
		ExpiresAt:        claim.ExpiresAt,
		WriterGeneration: b.generation,
		Evidence:         []byte("bff-test-writer-evidence"),
	}, nil
}

// setGeneration 设置后续回执携带的写端安全代次。
func (b *bffNonceBarrier) setGeneration(generation string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.generation = generation
}

// acceptedClaims 返回成功占用的 Nonce 数。
func (b *bffNonceBarrier) acceptedClaims() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.accepted
}

// bffState 保存内存事务替身的已提交状态。
type bffState struct {
	accounts         map[string]*pb.AdminAccountModel
	groups           map[string]*pb.AdminRoleGroupModel
	permissions      map[string]*pb.AdminGroupPermissionModel
	members          map[string]*pb.AdminGroupMemberModel
	delegates        map[string]*pb.AdminGroupDelegateModel
	sessions         map[string]*pb.AdminSessionModel
	audits           map[string]*pb.AdminAuditModel
	securityStates   map[string]*pb.AdminSecurityStateModel
	securityEvidence map[string]*pb.AdminSecurityEvidenceModel
	consumptions     map[string]*pb.AdminLoginConsumptionModel
	histories        []*pb.AdminRefreshHistoryModel
	retries          map[string]*pb.AdminRefreshRetryModel
}

// newBFFState 创建空的测试状态。
func newBFFState() *bffState {
	return &bffState{
		accounts:         make(map[string]*pb.AdminAccountModel),
		groups:           make(map[string]*pb.AdminRoleGroupModel),
		permissions:      make(map[string]*pb.AdminGroupPermissionModel),
		members:          make(map[string]*pb.AdminGroupMemberModel),
		delegates:        make(map[string]*pb.AdminGroupDelegateModel),
		sessions:         make(map[string]*pb.AdminSessionModel),
		audits:           make(map[string]*pb.AdminAuditModel),
		securityStates:   make(map[string]*pb.AdminSecurityStateModel),
		securityEvidence: make(map[string]*pb.AdminSecurityEvidenceModel),
		consumptions:     make(map[string]*pb.AdminLoginConsumptionModel),
		retries:          make(map[string]*pb.AdminRefreshRetryModel),
	}
}

// bffCloneProtoMap 深拷贝键到 Protobuf 消息的映射。
func bffCloneProtoMap[T proto.Message](source map[string]T) map[string]T {
	cloned := make(map[string]T, len(source))
	for key, value := range source {
		cloned[key] = proto.Clone(value).(T)
	}
	return cloned
}

// clone 深拷贝状态，使事务回滚与已提交快照互不影响。
func (s *bffState) clone() *bffState {
	cloned := newBFFState()
	cloned.accounts = bffCloneProtoMap(s.accounts)
	cloned.groups = bffCloneProtoMap(s.groups)
	cloned.permissions = bffCloneProtoMap(s.permissions)
	cloned.members = bffCloneProtoMap(s.members)
	cloned.delegates = bffCloneProtoMap(s.delegates)
	cloned.sessions = bffCloneProtoMap(s.sessions)
	cloned.audits = bffCloneProtoMap(s.audits)
	cloned.securityStates = bffCloneProtoMap(s.securityStates)
	cloned.securityEvidence = bffCloneProtoMap(s.securityEvidence)
	cloned.consumptions = bffCloneProtoMap(s.consumptions)
	cloned.retries = bffCloneProtoMap(s.retries)
	for _, history := range s.histories {
		cloned.histories = append(cloned.histories, proto.Clone(history).(*pb.AdminRefreshHistoryModel))
	}
	return cloned
}

// bffLoginConsumptionKey 返回登录消费记录键。
func bffLoginConsumptionKey(tenant, loginResultID string) string {
	return tenant + "\x00" + loginResultID
}

// bffRefreshRetryKey 返回刷新重试材料键。
func bffRefreshRetryKey(tenant, sessionID, attemptID string) string {
	return tenant + "\x00" + sessionID + "\x00" + attemptID
}

// bffRelationKey 返回角色组成员或委派关系键。
func bffRelationKey(tenant, groupID, accountID string) string {
	return tenant + "\x00" + groupID + "\x00" + accountID
}

// bffPermissionKey 返回组权限项关系键。
func bffPermissionKey(tenant, groupID, permissionID string) string {
	return tenant + "\x00" + groupID + "\x00" + permissionID
}

// bffEvidenceKey 返回安全恢复证据键。
func bffEvidenceKey(kind pb.AdminSecuritySubjectType, subjectID string) string {
	return fmt.Sprintf("%d|%s", int32(kind), subjectID)
}

// bffFake 是租户事务开启器与全部写原语的内存替身；写事务在提交时才发布暂存状态。
type bffFake struct {
	writeMu sync.Mutex
	stateMu sync.RWMutex
	state   *bffState
	callsMu sync.Mutex
	calls   []string
}

// record 追加一条事务原语调用记录。
func (f *bffFake) record(event string) {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	f.calls = append(f.calls, event)
}

// snapshot 返回已提交状态的深拷贝。
func (f *bffFake) snapshot() *bffState {
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	return f.state.clone()
}

// mutate 直接修改已提交状态，用于构造时钟推进、凭据过期与安全门切换等前置条件。
func (f *bffFake) mutate(fn func(*bffState)) {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	fn(f.state)
}

// BeginTenantTransaction 开启只读快照或串行写事务。
func (f *bffFake) BeginTenantTransaction(ctx context.Context, readOnly bool) (admin.ITenantTransaction, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if readOnly {
		f.record("begin-read")
		f.stateMu.RLock()
		state := f.state.clone()
		f.stateMu.RUnlock()
		return &bffTx{owner: f, state: state, readOnly: true}, nil
	}
	f.record("begin-write")
	f.writeMu.Lock()
	f.stateMu.RLock()
	state := f.state.clone()
	f.stateMu.RUnlock()
	return &bffTx{owner: f, state: state}, nil
}

// bffTx 是一次内存事务，同时实现会话账本、资格写入、管理写入与审计读取原语。
type bffTx struct {
	owner     *bffFake
	state     *bffState
	readOnly  bool
	releaseMu sync.Once
}

var (
	_ admin.ITenantTransaction        = (*bffTx)(nil)
	_ admin.ISessionLedger            = (*bffTx)(nil)
	_ admin.IQualificationStateWriter = (*bffTx)(nil)
	_ admin.IMutationStateWriter      = (*bffTx)(nil)
	_ admin.IAuditReader              = (*bffTx)(nil)
)

// release 释放写事务串行锁。
func (t *bffTx) release() {
	if t.readOnly {
		return
	}
	t.releaseMu.Do(func() { t.owner.writeMu.Unlock() })
}

// LockTenant 记录取锁；串行化由 BeginTenantTransaction 持有的写锁承担。
func (t *bffTx) LockTenant(context.Context, string, time.Time) error {
	t.owner.record("lock")
	return nil
}

// ReadAuthoritative 从当前暂存状态构造带受控读取时间、稳定排序的权威快照。
func (t *bffTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*admin.AuthoritativeSnapshot, error) {
	t.owner.record("snapshot")
	snapshot := &admin.AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range t.state.accounts {
		if account.TenantKey == tenant {
			snapshot.Accounts = append(snapshot.Accounts, proto.Clone(account).(*pb.AdminAccountModel))
		}
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool { return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id })
	for _, group := range t.state.groups {
		if group.TenantKey == tenant {
			snapshot.RoleGroups = append(snapshot.RoleGroups, proto.Clone(group).(*pb.AdminRoleGroupModel))
		}
	}
	sort.Slice(snapshot.RoleGroups, func(i, j int) bool { return snapshot.RoleGroups[i].Id < snapshot.RoleGroups[j].Id })
	for _, permission := range t.state.permissions {
		if permission.TenantKey == tenant {
			snapshot.GroupPermissions = append(
				snapshot.GroupPermissions,
				proto.Clone(permission).(*pb.AdminGroupPermissionModel),
			)
		}
	}
	sort.Slice(snapshot.GroupPermissions, func(i, j int) bool {
		left, right := snapshot.GroupPermissions[i], snapshot.GroupPermissions[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.PermissionId < right.PermissionId
	})
	for _, member := range t.state.members {
		if member.TenantKey == tenant {
			snapshot.GroupMembers = append(
				snapshot.GroupMembers,
				proto.Clone(member).(*pb.AdminGroupMemberModel),
			)
		}
	}
	sort.Slice(snapshot.GroupMembers, func(i, j int) bool {
		left, right := snapshot.GroupMembers[i], snapshot.GroupMembers[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.AccountId < right.AccountId
	})
	for _, delegate := range t.state.delegates {
		if delegate.TenantKey == tenant {
			snapshot.GroupDelegates = append(
				snapshot.GroupDelegates,
				proto.Clone(delegate).(*pb.AdminGroupDelegateModel),
			)
		}
	}
	sort.Slice(snapshot.GroupDelegates, func(i, j int) bool {
		left, right := snapshot.GroupDelegates[i], snapshot.GroupDelegates[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.AccountId < right.AccountId
	})
	for _, session := range t.state.sessions {
		if session.TenantKey == tenant {
			snapshot.Sessions = append(snapshot.Sessions, proto.Clone(session).(*pb.AdminSessionModel))
		}
	}
	sort.Slice(snapshot.Sessions, func(i, j int) bool {
		return snapshot.Sessions[i].SessionId < snapshot.Sessions[j].SessionId
	})
	for _, state := range t.state.securityStates {
		if state.TenantKey == tenant {
			snapshot.SecurityStates = append(
				snapshot.SecurityStates,
				proto.Clone(state).(*pb.AdminSecurityStateModel),
			)
		}
	}
	for _, evidence := range t.state.securityEvidence {
		if evidence.TenantKey == tenant {
			snapshot.SecurityEvidence = append(
				snapshot.SecurityEvidence,
				proto.Clone(evidence).(*pb.AdminSecurityEvidenceModel),
			)
		}
	}
	sort.Slice(snapshot.SecurityEvidence, func(i, j int) bool {
		return snapshot.SecurityEvidence[i].SubjectId < snapshot.SecurityEvidence[j].SubjectId
	})
	return snapshot, nil
}

// AppendAudit 把审计写入暂存状态，重复审计 ID 时返回错误。
func (t *bffTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	t.owner.record("append-audit")
	if _, exists := t.state.audits[audit.Id]; exists {
		return errors.New("测试事务替身：审计 ID 重复")
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 发布暂存状态并释放写锁。
func (t *bffTx) Commit(context.Context) error {
	t.owner.record("commit")
	if !t.readOnly {
		t.owner.stateMu.Lock()
		t.owner.state = t.state
		t.owner.stateMu.Unlock()
	}
	t.release()
	return nil
}

// Rollback 丢弃暂存状态并释放写锁。
func (t *bffTx) Rollback(context.Context) error {
	t.owner.record("rollback")
	t.release()
	return nil
}

// FindLoginConsumption 按租户与登录结果 ID 返回已提交消费记录副本。
func (t *bffTx) FindLoginConsumption(
	_ context.Context,
	tenantKey, loginResultID string,
) (*pb.AdminLoginConsumptionModel, error) {
	value := t.state.consumptions[bffLoginConsumptionKey(tenantKey, loginResultID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminLoginConsumptionModel), nil
}

// InsertLoginConsumption 保存登录消费记录，重复时返回错误。
func (t *bffTx) InsertLoginConsumption(
	_ context.Context,
	consumption *pb.AdminLoginConsumptionModel,
) error {
	key := bffLoginConsumptionKey(consumption.TenantKey, consumption.LoginResultId)
	if _, exists := t.state.consumptions[key]; exists {
		return errors.New("测试事务替身：登录消费记录重复")
	}
	t.state.consumptions[key] = proto.Clone(consumption).(*pb.AdminLoginConsumptionModel)
	return nil
}

// InsertSession 保存新会话，ID 重复时返回错误。
func (t *bffTx) InsertSession(_ context.Context, session *pb.AdminSessionModel) error {
	if _, exists := t.state.sessions[session.SessionId]; exists {
		return errors.New("测试事务替身：会话 ID 重复")
	}
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// UpdateSession 覆盖暂存会话，目标不存在时返回错误。
func (t *bffTx) UpdateSession(_ context.Context, session *pb.AdminSessionModel) error {
	if _, exists := t.state.sessions[session.SessionId]; !exists {
		return errors.New("测试事务替身：待更新会话不存在")
	}
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// FindRefreshHistory 按旧刷新摘要查找历史轮换证明。
func (t *bffTx) FindRefreshHistory(
	_ context.Context,
	tenantKey string,
	digest []byte,
) (*pb.AdminRefreshHistoryModel, error) {
	for _, history := range t.state.histories {
		if history.TenantKey == tenantKey && bytes.Equal(history.RefreshDigest, digest) {
			return proto.Clone(history).(*pb.AdminRefreshHistoryModel), nil
		}
	}
	return nil, nil
}

// InsertRefreshHistory 追加历史轮换证明副本。
func (t *bffTx) InsertRefreshHistory(_ context.Context, history *pb.AdminRefreshHistoryModel) error {
	t.state.histories = append(t.state.histories, proto.Clone(history).(*pb.AdminRefreshHistoryModel))
	return nil
}

// RefreshAttemptUsed 判断同一会话是否已使用指定刷新尝试 ID。
func (t *bffTx) RefreshAttemptUsed(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (bool, error) {
	for _, history := range t.state.histories {
		if history.TenantKey == tenantKey && history.SessionId == sessionID &&
			history.SupersededByAttemptId == attemptID {
			return true, nil
		}
	}
	return false, nil
}

// FindRefreshRetry 返回同一次刷新尝试的受保护重试材料副本。
func (t *bffTx) FindRefreshRetry(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (*pb.AdminRefreshRetryModel, error) {
	value := t.state.retries[bffRefreshRetryKey(tenantKey, sessionID, attemptID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminRefreshRetryModel), nil
}

// InsertRefreshRetry 保存刷新重试材料，重复尝试 ID 时返回错误。
func (t *bffTx) InsertRefreshRetry(_ context.Context, retry *pb.AdminRefreshRetryModel) error {
	key := bffRefreshRetryKey(retry.TenantKey, retry.SessionId, retry.RefreshAttemptId)
	if _, exists := t.state.retries[key]; exists {
		return errors.New("测试事务替身：刷新尝试已存在")
	}
	t.state.retries[key] = proto.Clone(retry).(*pb.AdminRefreshRetryModel)
	return nil
}

// DeleteExpiredRefreshRetries 删除指定会话中逻辑已过期的重试材料。
func (t *bffTx) DeleteExpiredRefreshRetries(
	_ context.Context,
	tenantKey, sessionID string,
	at int64,
) error {
	for key, retry := range t.state.retries {
		if retry.TenantKey == tenantKey && retry.SessionId == sessionID &&
			retry.LogicalExpiresAt <= at {
			delete(t.state.retries, key)
		}
	}
	return nil
}

// InsertAccount 在暂存状态插入账号副本。
func (t *bffTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
	if _, exists := t.state.accounts[account.Id]; exists {
		return errors.New("测试事务替身：账号 ID 重复")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// UpdateAccount 在暂存状态覆盖目标账号。
func (t *bffTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试事务替身：更新目标账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态新增成员绑定。
func (t *bffTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	key := bffRelationKey(member.TenantKey, member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试事务替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 删除指定成员绑定，不存在时返回错误。
func (t *bffTx) DeleteGroupMember(_ context.Context, tenantKey, groupID, accountID string) error {
	key := bffRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试事务替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 删除指定组委派，不存在时返回错误。
func (t *bffTx) DeleteGroupDelegate(_ context.Context, tenantKey, groupID, accountID string) error {
	key := bffRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试事务替身：待删除委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 覆盖角色组委派版本与更新时间。
func (t *bffTx) UpdateRoleGroupDelegationVersion(
	_ context.Context,
	tenantKey, groupID string,
	version uint64,
	updatedAt int64,
) error {
	group, exists := t.state.groups[groupID]
	if !exists || group.TenantKey != tenantKey {
		return errors.New("测试事务替身：待更新角色组不存在")
	}
	updated := proto.Clone(group).(*pb.AdminRoleGroupModel)
	updated.DelegationVersion = version
	updated.UpdatedAt = updatedAt
	t.state.groups[groupID] = updated
	return nil
}

// InsertRoleGroup 插入角色组副本。
func (t *bffTx) InsertRoleGroup(_ context.Context, group *pb.AdminRoleGroupModel) error {
	if _, exists := t.state.groups[group.Id]; exists {
		return errors.New("测试事务替身：角色组 ID 重复")
	}
	t.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	return nil
}

// UpdateRoleGroup 覆盖角色组副本。
func (t *bffTx) UpdateRoleGroup(_ context.Context, group *pb.AdminRoleGroupModel) error {
	if _, exists := t.state.groups[group.Id]; !exists {
		return errors.New("测试事务替身：更新目标角色组不存在")
	}
	t.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	return nil
}

// DeleteRoleGroup 删除角色组。
func (t *bffTx) DeleteRoleGroup(_ context.Context, tenantKey, groupID string) error {
	group, exists := t.state.groups[groupID]
	if !exists || group.TenantKey != tenantKey {
		return errors.New("测试事务替身：待删除角色组不存在")
	}
	delete(t.state.groups, groupID)
	return nil
}

// InsertGroupPermission 新增组权限项关系。
func (t *bffTx) InsertGroupPermission(_ context.Context, permission *pb.AdminGroupPermissionModel) error {
	key := bffPermissionKey(permission.TenantKey, permission.GroupId, permission.PermissionId)
	if _, exists := t.state.permissions[key]; exists {
		return errors.New("测试事务替身：组权限项已存在")
	}
	t.state.permissions[key] = proto.Clone(permission).(*pb.AdminGroupPermissionModel)
	return nil
}

// DeleteGroupPermission 删除组权限项关系。
func (t *bffTx) DeleteGroupPermission(_ context.Context, tenantKey, groupID, permissionID string) error {
	key := bffPermissionKey(tenantKey, groupID, permissionID)
	if _, exists := t.state.permissions[key]; !exists {
		return errors.New("测试事务替身：待删除组权限项不存在")
	}
	delete(t.state.permissions, key)
	return nil
}

// InsertGroupDelegate 新增组委派关系。
func (t *bffTx) InsertGroupDelegate(_ context.Context, delegate *pb.AdminGroupDelegateModel) error {
	key := bffRelationKey(delegate.TenantKey, delegate.GroupId, delegate.AccountId)
	if _, exists := t.state.delegates[key]; exists {
		return errors.New("测试事务替身：组委派已存在")
	}
	t.state.delegates[key] = proto.Clone(delegate).(*pb.AdminGroupDelegateModel)
	return nil
}

// ListTenantAudits 返回本租户已提交历史审计副本。
func (t *bffTx) ListTenantAudits(_ context.Context, tenantKey string) ([]*pb.AdminAuditModel, error) {
	audits := make([]*pb.AdminAuditModel, 0, len(t.state.audits))
	for _, audit := range t.state.audits {
		if audit != nil && audit.TenantKey == tenantKey {
			audits = append(audits, proto.Clone(audit).(*pb.AdminAuditModel))
		}
	}
	return audits, nil
}

// bffID 返回 32 位小写十六进制合成 ID。
func bffID(value int) string { return fmt.Sprintf("%032x", value) }

// bffAllPermissions 返回七项权限的稳定列表。
func bffAllPermissions() []admin.Permission {
	return []admin.Permission{
		admin.PermissionViewAccountPermissions,
		admin.PermissionAssignAccountPermissions,
		admin.PermissionViewRolePermissions,
		admin.PermissionCreateRolePermissions,
		admin.PermissionEditRolePermissions,
		admin.PermissionCopyRolePermissions,
		admin.PermissionDeleteRolePermissions,
	}
}

// seedBFFState 预置内置超管组、七项权限与一个启用的普通组；账号与会话仍由公开登录入口创建。
func seedBFFState(state *bffState, tenant string, now time.Time) {
	micros := now.UnixMicro()
	builtinID := bffID(104)
	state.groups[builtinID] = &pb.AdminRoleGroupModel{
		Id: builtinID, TenantKey: tenant, Name: "内置超管组", BuiltinKey: "super_admin", Enabled: true,
		PermissionVersion: 1, DelegationVersion: 1, CreatedAt: micros, UpdatedAt: micros,
	}
	for _, permission := range bffAllPermissions() {
		state.permissions[bffPermissionKey(tenant, builtinID, string(permission))] = &pb.AdminGroupPermissionModel{
			TenantKey: tenant, GroupId: builtinID, PermissionId: string(permission), CreatedAt: micros,
		}
	}
	ordinaryID := bffID(105)
	state.groups[ordinaryID] = &pb.AdminRoleGroupModel{
		Id: ordinaryID, TenantKey: tenant, Name: "合成普通组", Enabled: true,
		PermissionVersion: 1, DelegationVersion: 1, CreatedAt: micros, UpdatedAt: micros,
	}
}

// bffSeedTargetAccount 预置一个在职、非超管的目标账号，用于管理写入用例。
func bffSeedTargetAccount(state *bffState, tenant string, now time.Time) string {
	id := bffID(201)
	micros := now.UnixMicro()
	state.accounts[id] = &pb.AdminAccountModel{
		Id: id, TenantKey: tenant, UnionId: "union-bff-target", Name: "目标账号",
		QualificationState: pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		SuperAdminState:    pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE,
		LastVerifiedAt:     micros, BindingVersion: 1, CreatedAt: micros, UpdatedAt: micros,
	}
	return id
}

// bffRequireProtoMapEqual 逐项比较两个 Protobuf 消息映射，报告首个差异。
func bffRequireProtoMapEqual[T proto.Message](
	t *testing.T,
	label, kind string,
	got, want map[string]T,
) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %s 数量 = %d; want %d", label, kind, len(got), len(want))
	}
	for key, expected := range want {
		actual, exists := got[key]
		if !exists || !proto.Equal(actual, expected) {
			t.Fatalf("%s: %s[%s] 发生非预期变化; got = %v; want = %v", label, kind, key, actual, expected)
		}
	}
}

// bffRequireStateEqual 逐对象比较全部已提交状态，确保拒绝没有产生业务写入或成功审计。
func bffRequireStateEqual(t *testing.T, label string, got, want *bffState) {
	t.Helper()
	bffRequireProtoMapEqual(t, label, "accounts", got.accounts, want.accounts)
	bffRequireProtoMapEqual(t, label, "groups", got.groups, want.groups)
	bffRequireProtoMapEqual(t, label, "permissions", got.permissions, want.permissions)
	bffRequireProtoMapEqual(t, label, "members", got.members, want.members)
	bffRequireProtoMapEqual(t, label, "delegates", got.delegates, want.delegates)
	bffRequireProtoMapEqual(t, label, "sessions", got.sessions, want.sessions)
	bffRequireProtoMapEqual(t, label, "audits", got.audits, want.audits)
	bffRequireProtoMapEqual(t, label, "security_states", got.securityStates, want.securityStates)
	bffRequireProtoMapEqual(t, label, "security_evidence", got.securityEvidence, want.securityEvidence)
	bffRequireProtoMapEqual(t, label, "consumptions", got.consumptions, want.consumptions)
	bffRequireProtoMapEqual(t, label, "refresh_retries", got.retries, want.retries)
	if len(got.histories) != len(want.histories) {
		t.Fatalf("%s: refresh_histories 数量 = %d; want %d", label, len(got.histories), len(want.histories))
	}
	for index := range want.histories {
		if !proto.Equal(got.histories[index], want.histories[index]) {
			t.Fatalf("%s: refresh_histories[%d] 发生非预期变化; got = %v; want = %v",
				label, index, got.histories[index], want.histories[index])
		}
	}
}

// bffTestEnv 聚合真实 admin 模块、真实注册路由、生产 BFF v1 适配器与进程内替身。
type bffTestEnv struct {
	t                 *testing.T
	fixture           *bffFixture
	clock             *bffClock
	fake              *bffFake
	barrier           *bffNonceBarrier
	directory         *bffDirectory
	alerts            *bffAlerts
	module            *admin.Module
	pipeline          *middleware.Pipeline
	engine            *gin.Engine
	signingSecrets    map[string][]byte
	encryptionSecrets map[string][]byte
	nonceSequence     int
}

// newBFFTestEnv 用 testdata/bff_v1.json 的合成密钥与受控时钟构造完整被测环境。
func newBFFTestEnv(t *testing.T) *bffTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	fixture := loadBFFFixture(t)
	clockTime, err := time.Parse(time.RFC3339, fixture.ClockRFC3339)
	if err != nil {
		t.Fatalf("解析 fixture.clock_rfc3339 失败: %v", err)
	}
	clock := &bffClock{now: clockTime.UTC()}

	signingSecrets := make(map[string][]byte, len(fixture.SigningKeys))
	signingMaterials := make([]middleware.KeyMaterial, 0, len(fixture.SigningKeys))
	for _, key := range fixture.SigningKeys {
		secret := bffDecodeBase64URL(t, "签名密钥 "+key.ID, key.SecretBase64URL)
		signingSecrets[key.ID] = secret
		signingMaterials = append(signingMaterials, middleware.KeyMaterial{ID: key.ID, Secret: secret})
	}
	encryptionSecrets := make(map[string][]byte, len(fixture.EncryptionKeys))
	encryptionMaterials := make([]middleware.KeyMaterial, 0, len(fixture.EncryptionKeys))
	for _, key := range fixture.EncryptionKeys {
		secret := bffDecodeBase64URL(t, "加密密钥 "+key.ID, key.SecretBase64URL)
		encryptionSecrets[key.ID] = secret
		encryptionMaterials = append(encryptionMaterials, middleware.KeyMaterial{ID: key.ID, Secret: secret})
	}

	fake := &bffFake{state: newBFFState()}
	seedBFFState(fake.state, fixture.TenantKey, clock.Now())
	directory := &bffDirectory{}
	alerts := &bffAlerts{}
	responder, err := handler.NewErrorResponder(admin.BusinessErrorMapping())
	if err != nil {
		t.Fatalf("handler.NewErrorResponder() error = %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	options := admin.Options{
		Feishu: admin.FeishuOptions{
			TenantKey:            fixture.TenantKey,
			AppID:                "cli_bff_vector_test",
			AppSecretRef:         "env:BFF_VECTOR_APP_SECRET",
			VerificationTokenRef: "env:BFF_VECTOR_VERIFICATION_TOKEN",
			EncryptKeyRef:        "env:BFF_VECTOR_ENCRYPT_KEY",
		},
		Review: admin.ReviewOptions{
			BatchSize: 100, BatchTimeout: 5*time.Minute + 2*time.Second, QueryTimeout: time.Second,
			RetryLimit: 2, RetryInterval: 0, Budget: 7 * time.Minute,
		},
	}
	module, err := admin.NewModule(admin.ModuleOptions{
		Options:   options,
		Opener:    fake,
		Now:       clock.Now,
		Directory: directory,
		Protector: bffProtector{},
		Alerts:    alerts,
		Secrets: admin.FeishuSecrets{
			AppSecret: "bff-test-app-secret", VerificationToken: "bff-test-verification-token",
			EncryptKey: "bff-test-encrypt-key",
		},
		Review: admin.ReviewRuntimeOptions{
			InstanceID: "bff-vector-test", LeaseDuration: 5*time.Minute + 3*time.Second,
			DueAfter: time.Minute, PersistenceBudget: 5 * time.Millisecond, Interval: 30 * time.Second,
		},
		Logger: logger, Responder: responder,
	})
	if err != nil {
		t.Fatalf("admin.NewModule() error = %v", err)
	}
	signingRing, err := middleware.NewSigningKeyRing(fixture.ActiveSigningKeyID, signingMaterials)
	if err != nil {
		t.Fatalf("middleware.NewSigningKeyRing() error = %v", err)
	}
	encryptionRing, err := middleware.NewEncryptionKeyRing(fixture.ActiveEncryptionKeyID, encryptionMaterials)
	if err != nil {
		t.Fatalf("middleware.NewEncryptionKeyRing() error = %v", err)
	}
	barrier := &bffNonceBarrier{clock: clock, entries: make(map[string]time.Time), generation: "0"}
	pipeline, err := middleware.BuildPipeline(middleware.PipelineOptions{
		Clock:            clock,
		Responder:        responder,
		Logger:           logger,
		RateLimiter:      bffAllowAllLimiter{},
		MaxRequestBytes:  1 << 20,
		MaxResponseBytes: 1 << 20,
		Protection: middleware.ProtectionOptions{
			Scope:          fixture.Scope,
			RequestWindow:  time.Duration(fixture.RequestWindowSeconds) * time.Second,
			NonceRetention: time.Duration(fixture.NonceRetentionSeconds) * time.Second,
			SigningKeys:    signingRing,
			EncryptionKeys: encryptionRing,
			Canonicalizer:  middleware.NewBFFV1Canonicalizer(),
			Codec:          middleware.NewBFFV1Codec(),
			NonceBarrier:   barrier,
			IngressGate:    module,
			Authenticator:  module,
		},
	})
	if err != nil {
		t.Fatalf("middleware.BuildPipeline() error = %v", err)
	}
	engine := gin.New()
	if err := module.RegisterBFF(engine, pipeline.Ingress()); err != nil {
		t.Fatalf("admin.Module.RegisterBFF() error = %v", err)
	}
	return &bffTestEnv{
		t: t, fixture: fixture, clock: clock, fake: fake, barrier: barrier,
		directory: directory, alerts: alerts, module: module, pipeline: pipeline, engine: engine,
		signingSecrets: signingSecrets, encryptionSecrets: encryptionSecrets,
	}
}

// nextNonce 返回当前环境唯一的合成请求 Nonce。
func (e *bffTestEnv) nextNonce() string {
	e.nonceSequence++
	return fmt.Sprintf("bff-test-nonce-%05d", e.nonceSequence)
}

// bffHMAC 使用标准库 HMAC-SHA256 计算测试请求/向量签名。
func bffHMAC(secret, message []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(message)
	return mac.Sum(nil)
}

// bffDecodeBase64URLStrict 显式校验冻结 base64url 字符集（拒绝 CR/LF、空白、标准 base64 字符与填充）
// 后以 Strict 解码，避免标准库解码器默认忽略换行。
func bffDecodeBase64URLStrict(label, value string) ([]byte, error) {
	if value == "" {
		return nil, fmt.Errorf("%s 为空", label)
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		switch {
		case character >= 'A' && character <= 'Z':
			continue
		case character >= 'a' && character <= 'z':
			continue
		case character >= '0' && character <= '9':
			continue
		case character == '-' || character == '_':
			continue
		case character == '=':
			return nil, fmt.Errorf("%s 必须是无填充 base64url", label)
		default:
			return nil, fmt.Errorf("%s 在位置 %d 含非法 base64url 字符 %q", label, index, character)
		}
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("%s 严格 base64url 解码失败: %w", label, err)
	}
	return decoded, nil
}

// bffDecodeBase64URL 是 bff 测试侧的严格 base64url 解码辅助函数。
func bffDecodeBase64URL(t *testing.T, label, value string) []byte {
	t.Helper()
	decoded, err := bffDecodeBase64URLStrict(label, value)
	if err != nil {
		t.Fatalf("%v; value=%q; want 严格 base64url 无错误", err, value)
	}
	return decoded
}

// bffSealAESGCM 用固定 Nonce 执行 AES-256-GCM，返回含认证标签的密文。
func bffSealAESGCM(key, nonce, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("AES-GCM nonce 长度 = %d; want %d", len(nonce), gcm.NonceSize())
	}
	return gcm.Seal(nil, nonce, plaintext, nil), nil
}

// bffTestEncryptionJSON 是测试侧独立构造的 encryption 对象。
type bffTestEncryptionJSON struct {
	KeyID      string `json:"key_id"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// bffTestRequestEnvelopeJSON 是测试侧独立构造的 BFF v1 请求信封。
type bffTestRequestEnvelopeJSON struct {
	Scope        string                 `json:"scope"`
	Purpose      string                 `json:"purpose"`
	IssuedAt     int64                  `json:"issued_at"`
	Nonce        string                 `json:"nonce"`
	SigningKeyID string                 `json:"signing_key_id"`
	Signature    string                 `json:"signature"`
	Encryption   *bffTestEncryptionJSON `json:"encryption,omitempty"`
}

// bffTestResponseEnvelopeJSON 是测试侧独立解析的 BFF v1 响应信封。
type bffTestResponseEnvelopeJSON struct {
	Scope         string                 `json:"scope"`
	IssuedAt      int64                  `json:"issued_at"`
	SigningKeyID  string                 `json:"signing_key_id"`
	Signature     string                 `json:"signature"`
	Method        string                 `json:"method"`
	Path          string                 `json:"path"`
	Nonce         string                 `json:"nonce"`
	RequestDigest string                 `json:"request_digest"`
	Status        int                    `json:"status"`
	Encryption    *bffTestEncryptionJSON `json:"encryption"`
}

// bffCallSpec 描述一条经生产签名规范化与真实路由发送的请求。
type bffCallSpec struct {
	method          string
	path            string
	query           url.Values
	authorization   string
	purpose         string
	nonce           string
	issuedAt        time.Time
	signingKeyID    string
	plaintext       []byte
	encryptionKeyID string
	encryptionNonce []byte
	cookie          string
}

// bffSignedCall 保存已签名请求、规范字节与原请求响应绑定。
type bffSignedCall struct {
	request     *http.Request
	canonical   []byte
	binding     middleware.ResponseBinding
	rawEnvelope string
}

// newSignedCall 按冻结协议构造请求信封、签名与原始 HTTP 请求。
func (e *bffTestEnv) newSignedCall(t *testing.T, spec bffCallSpec) *bffSignedCall {
	t.Helper()
	if spec.nonce == "" {
		spec.nonce = e.nextNonce()
	}
	if spec.issuedAt.IsZero() {
		spec.issuedAt = e.clock.Now()
	}
	spec.issuedAt = time.Unix(spec.issuedAt.Unix(), 0).UTC()
	if spec.signingKeyID == "" {
		spec.signingKeyID = e.fixture.ActiveSigningKeyID
	}
	if spec.plaintext != nil && spec.encryptionKeyID == "" {
		spec.encryptionKeyID = e.fixture.ActiveEncryptionKeyID
	}
	scope := middleware.SigningScope{
		Method: spec.method, Path: spec.path, Query: spec.query,
		Authorization: spec.authorization, Purpose: spec.purpose,
		IssuedAt: spec.issuedAt, Nonce: spec.nonce, Scope: e.fixture.Scope,
		SigningKeyID: spec.signingKeyID,
	}
	var encryption *bffTestEncryptionJSON
	if spec.plaintext != nil {
		key := e.encryptionSecrets[spec.encryptionKeyID]
		if len(key) == 0 {
			t.Fatalf("加密密钥 %q 未在 fixture 注入", spec.encryptionKeyID)
		}
		nonce := append([]byte(nil), spec.encryptionNonce...)
		if len(nonce) == 0 {
			nonce = make([]byte, 12)
			if _, err := rand.Read(nonce); err != nil {
				t.Fatalf("生成加密 Nonce 失败: %v", err)
			}
		}
		ciphertext, err := bffSealAESGCM(key, nonce, spec.plaintext)
		if err != nil {
			t.Fatalf("封装测试请求体失败: %v", err)
		}
		scope.Body = &middleware.EncryptedBody{
			KeyID: spec.encryptionKeyID, Nonce: nonce, Ciphertext: ciphertext,
		}
		encryption = &bffTestEncryptionJSON{
			KeyID:      spec.encryptionKeyID,
			Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
			Ciphertext: base64.RawURLEncoding.EncodeToString(ciphertext),
		}
	}
	canonical, err := middleware.NewBFFV1Canonicalizer().CanonicalRequest(scope)
	if err != nil {
		t.Fatalf("CanonicalRequest() error = %v", err)
	}
	secret := e.signingSecrets[spec.signingKeyID]
	if len(secret) == 0 {
		t.Fatalf("签名密钥 %q 未在 fixture 注入", spec.signingKeyID)
	}
	wire := bffTestRequestEnvelopeJSON{
		Scope: e.fixture.Scope, Purpose: spec.purpose, IssuedAt: spec.issuedAt.Unix(),
		Nonce: spec.nonce, SigningKeyID: spec.signingKeyID,
		Signature:  base64.RawURLEncoding.EncodeToString(bffHMAC(secret, canonical)),
		Encryption: encryption,
	}
	rawEnvelope, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("json.Marshal(request envelope) error = %v", err)
	}
	target := spec.path
	if len(spec.query) > 0 {
		target += "?" + spec.query.Encode()
	}
	request := httptest.NewRequest(spec.method, "https://bff.test"+target, nil)
	request.Header.Set(middleware.BFFV1EnvelopeHeader, string(rawEnvelope))
	if spec.authorization != "" {
		request.Header.Set("Authorization", spec.authorization)
	}
	if spec.cookie != "" {
		request.Header.Set("Cookie", spec.cookie)
	}
	return &bffSignedCall{
		request: request, canonical: canonical, rawEnvelope: string(rawEnvelope),
		binding: middleware.ResponseBinding{
			Method: strings.ToUpper(spec.method), Path: spec.path, Scope: e.fixture.Scope,
			Nonce: spec.nonce, RequestDigest: sha256.Sum256(canonical),
		},
	}
}

// bffRawResult 是一次实际 gin 路由调用的原始 HTTP 结果。
type bffRawResult struct {
	status  int
	header  http.Header
	rawBody []byte
}

// sendSigned 通过真实注册的 gin 引擎发送请求。
func (e *bffTestEnv) sendSigned(t *testing.T, signed *bffSignedCall) bffRawResult {
	t.Helper()
	recorder := httptest.NewRecorder()
	e.engine.ServeHTTP(recorder, signed.request)
	return bffRawResult{status: recorder.Code, header: recorder.Header(), rawBody: append([]byte(nil), recorder.Body.Bytes()...)}
}

// bffDecodedResponse 保存响应信封解析、验签与解密结果。
type bffDecodedResponse struct {
	envelope  bffTestResponseEnvelopeJSON
	protected middleware.ProtectedResponse
	status    int
	plaintext []byte
}

// bffCallResult 是一次经真实路由与响应保护验证的调用结果。
type bffCallResult struct {
	status    int
	header    http.Header
	rawBody   []byte
	binding   middleware.ResponseBinding
	decoded   bffDecodedResponse
	trusted   bool
	decodeErr error
}

// bffProtectedFromEnvelope 将响应信封的 base64url 字节还原为受保护响应语义结构。
func bffProtectedFromEnvelope(t *testing.T, wire bffTestResponseEnvelopeJSON) middleware.ProtectedResponse {
	t.Helper()
	signature := bffDecodeBase64URL(t, "响应 signature", wire.Signature)
	digest, err := hex.DecodeString(wire.RequestDigest)
	if err != nil || len(digest) != sha256.Size {
		t.Fatalf("响应 request_digest = %q 无效: %v", wire.RequestDigest, err)
	}
	var requestDigest [sha256.Size]byte
	copy(requestDigest[:], digest)
	if wire.Encryption == nil {
		t.Fatalf("响应信封缺少 encryption")
	}
	nonce := bffDecodeBase64URL(t, "响应 encryption.nonce", wire.Encryption.Nonce)
	ciphertext := bffDecodeBase64URL(t, "响应 encryption.ciphertext", wire.Encryption.Ciphertext)
	return middleware.ProtectedResponse{
		Binding: middleware.ResponseBinding{
			Method: wire.Method, Path: wire.Path, Scope: wire.Scope, Nonce: wire.Nonce,
			RequestDigest: requestDigest,
		},
		IssuedAt: time.Unix(wire.IssuedAt, 0).UTC(), Status: wire.Status,
		Body:         &middleware.EncryptedBody{KeyID: wire.Encryption.KeyID, Nonce: nonce, Ciphertext: ciphertext},
		SigningKeyID: wire.SigningKeyID, Signature: signature,
	}
}

// decodeProtectedResponse 解析信封并按原请求绑定验证签名后才解密。
func (e *bffTestEnv) decodeProtectedResponse(
	raw []byte,
	binding middleware.ResponseBinding,
) (bffDecodedResponse, error) {
	var wire bffTestResponseEnvelopeJSON
	if err := json.Unmarshal(raw, &wire); err != nil {
		return bffDecodedResponse{}, fmt.Errorf("解析响应信封 JSON 失败: %w", err)
	}
	if wire.Signature == "" || wire.Encryption == nil {
		return bffDecodedResponse{}, errors.New("响应不是 BFF v1 受保护信封")
	}
	signature, err := bffDecodeBase64URLStrict("响应 signature", wire.Signature)
	if err != nil {
		return bffDecodedResponse{}, err
	}
	digest, err := hex.DecodeString(wire.RequestDigest)
	if err != nil || len(digest) != sha256.Size {
		return bffDecodedResponse{}, fmt.Errorf("响应 request_digest 无效: %q", wire.RequestDigest)
	}
	var requestDigest [sha256.Size]byte
	copy(requestDigest[:], digest)
	nonce, err := bffDecodeBase64URLStrict("响应 encryption.nonce", wire.Encryption.Nonce)
	if err != nil {
		return bffDecodedResponse{}, err
	}
	ciphertext, err := bffDecodeBase64URLStrict("响应 encryption.ciphertext", wire.Encryption.Ciphertext)
	if err != nil {
		return bffDecodedResponse{}, err
	}
	protected := middleware.ProtectedResponse{
		Binding: middleware.ResponseBinding{
			Method: wire.Method, Path: wire.Path, Scope: wire.Scope, Nonce: wire.Nonce,
			RequestDigest: requestDigest,
		},
		IssuedAt: time.Unix(wire.IssuedAt, 0).UTC(), Status: wire.Status,
		Body:         &middleware.EncryptedBody{KeyID: wire.Encryption.KeyID, Nonce: nonce, Ciphertext: ciphertext},
		SigningKeyID: wire.SigningKeyID, Signature: signature,
	}
	decoded := bffDecodedResponse{envelope: wire, protected: protected}
	status, plaintext, verifyErr := e.pipeline.VerifyResponse(binding, protected)
	if verifyErr != nil {
		return decoded, verifyErr
	}
	decoded.status = status
	decoded.plaintext = plaintext
	return decoded, nil
}

// buildCallResult 用原始响应构造调用结果，并尝试按原请求绑定验证响应。
func (e *bffTestEnv) buildCallResult(
	t *testing.T,
	signed *bffSignedCall,
	raw bffRawResult,
) bffCallResult {
	t.Helper()
	result := bffCallResult{
		status: raw.status, header: raw.header, rawBody: raw.rawBody, binding: signed.binding,
	}
	decoded, err := e.decodeProtectedResponse(raw.rawBody, signed.binding)
	result.decoded = decoded
	if err != nil {
		result.decodeErr = err
		return result
	}
	result.trusted = true
	return result
}

// callSigned 发送请求并返回可断言响应保护状态的调用结果。
func (e *bffTestEnv) callSigned(t *testing.T, signed *bffSignedCall) bffCallResult {
	t.Helper()
	return e.buildCallResult(t, signed, e.sendSigned(t, signed))
}

// callSpec 便捷地签署并发送一条调用规格。
func (e *bffTestEnv) callSpec(t *testing.T, spec bffCallSpec) bffCallResult {
	t.Helper()
	return e.callSigned(t, e.newSignedCall(t, spec))
}

// requireTrustedSuccess 断言响应已通过原请求绑定、签名和时间窗验证且 HTTP 200。
func (r *bffCallResult) requireTrustedSuccess(t *testing.T, dst proto.Message) {
	t.Helper()
	if !r.trusted {
		t.Fatalf("响应受保护验证 = (status=%d, err=%v, body=%s); want trusted=true err=nil", r.status, r.decodeErr, r.rawBody)
	}
	if r.status != http.StatusOK || r.decoded.status != http.StatusOK {
		t.Fatalf("HTTP 状态 = %d（解码状态 %d）; want 200; plaintext=%s", r.status, r.decoded.status, r.decoded.plaintext)
	}
	var envelope struct {
		Code int32  `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(r.decoded.plaintext, &envelope); err != nil {
		t.Fatalf("解析成功响应错误信封失败: %v; plaintext=%s", err, r.decoded.plaintext)
	}
	if envelope.Code != 0 || envelope.Msg != "" {
		t.Fatalf("成功响应错误信封 = (code=%d,msg=%q); want (0,\"\"); plaintext=%s",
			envelope.Code, envelope.Msg, r.decoded.plaintext)
	}
	if dst != nil {
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(r.decoded.plaintext, dst); err != nil {
			t.Fatalf("ProtoJSON 解码响应失败: %v; plaintext=%s", err, r.decoded.plaintext)
		}
	}
}

// bffPublicError 是业务响应明文中的 code/msg 信封。
type bffPublicError struct {
	Code int32  `json:"code"`
	Msg  string `json:"msg"`
}

// publicError 解析已验明文的业务错误码与兼容消息。
func (r *bffCallResult) publicError(t *testing.T) (int32, string) {
	t.Helper()
	if !r.trusted {
		t.Fatalf("读取业务码前响应受保护验证 = (status=%d, err=%v, body=%s); want trusted=true err=nil",
			r.status, r.decodeErr, r.rawBody)
	}
	var envelope bffPublicError
	if err := json.Unmarshal(r.decoded.plaintext, &envelope); err != nil {
		t.Fatalf("解析业务错误信封失败: %v; plaintext=%s", err, r.decoded.plaintext)
	}
	return envelope.Code, envelope.Msg
}

// requireTrustedBusinessError 断言受保护响应的业务错误码、HTTP 状态与公开兼容消息。
func (r *bffCallResult) requireTrustedBusinessError(t *testing.T, want pb.ErrorCode, wantHTTP int) {
	t.Helper()
	if !r.trusted {
		t.Fatalf("响应受保护验证 = (status=%d, err=%v, body=%s); want trusted=true err=nil",
			r.status, r.decodeErr, r.rawBody)
	}
	if r.status != wantHTTP || r.decoded.status != wantHTTP {
		t.Fatalf("HTTP 状态 = %d（解码状态 %d）; want %d; plaintext=%s", r.status, r.decoded.status, wantHTTP, r.decoded.plaintext)
	}
	code, message := r.publicError(t)
	if code != int32(want) {
		t.Fatalf("业务错误码 = %d; want %d; plaintext=%s", code, want, r.decoded.plaintext)
	}
	public, exists := admin.BusinessErrorMapping()[int32(want)]
	if !exists {
		t.Fatalf("BusinessErrorMapping() 缺少 %v 的公开映射", want)
	}
	if message == "" || message != public.Msg {
		t.Fatalf("公开兼容消息 = %q; want %q", message, public.Msg)
	}
}

// requireUntrustedFrameworkError 断言请求在建立可信上下文前被统一框架错误拒绝。
func (r *bffCallResult) requireUntrustedFrameworkError(t *testing.T, wantHTTP int) {
	t.Helper()
	if r.trusted {
		t.Fatalf("框架错误响应受保护验证 = (trusted=%v, status=%d, plaintext=%s); want trusted=false",
			r.trusted, r.status, r.decoded.plaintext)
	}
	if r.status != wantHTTP {
		t.Fatalf("HTTP 状态 = %d; want %d; body=%s", r.status, wantHTTP, r.rawBody)
	}
	var envelope bffPublicError
	if err := json.Unmarshal(r.rawBody, &envelope); err != nil {
		t.Fatalf("解析框架错误信封失败: %v; body=%s", err, r.rawBody)
	}
	if envelope.Code != int32(packet.ErrorCode_UNKNOWN) || envelope.Msg == "" {
		t.Fatalf("框架错误 = (code=%d,msg=%q); want (code=%d,非空消息); body=%s",
			envelope.Code, envelope.Msg, int32(packet.ErrorCode_UNKNOWN), r.rawBody)
	}
}

// bffJSONPayload 把测试载荷编码为 JSON 字节。
func bffJSONPayload(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%T) error = %v", value, err)
	}
	return raw
}

// newFixtureSignedCall 用固定向量构造真实信封与签名请求，并独立校验摘要和密文。
func (e *bffTestEnv) newFixtureSignedCall(t *testing.T, vector bffVectorFixture) *bffSignedCall {
	t.Helper()
	scope := middleware.SigningScope{
		Method: vector.Method, Path: vector.Path, Authorization: vector.Authorization,
		Purpose: vector.Purpose, IssuedAt: time.Unix(vector.IssuedAt, 0).UTC(),
		Nonce: vector.Nonce, Scope: vector.Scope, SigningKeyID: vector.SigningKeyID,
	}
	var encryption *bffTestEncryptionJSON
	if vector.Ciphertext != "" {
		nonce := bffDecodeBase64URL(t, "向量 "+vector.Name+" encryption nonce", vector.EncryptionNonce)
		ciphertext := bffDecodeBase64URL(t, "向量 "+vector.Name+" ciphertext", vector.Ciphertext)
		key := e.encryptionSecrets[vector.EncryptionKeyID]
		computed, err := bffSealAESGCM(key, nonce, []byte(vector.Plaintext))
		if err != nil || !bytes.Equal(computed, ciphertext) {
			t.Fatalf("向量 %s 的固定密文与明文字节不一致: err=%v", vector.Name, err)
		}
		scope.Body = &middleware.EncryptedBody{KeyID: vector.EncryptionKeyID, Nonce: nonce, Ciphertext: ciphertext}
		encryption = &bffTestEncryptionJSON{
			KeyID: vector.EncryptionKeyID, Nonce: vector.EncryptionNonce, Ciphertext: vector.Ciphertext,
		}
	}
	canonical, err := middleware.NewBFFV1Canonicalizer().CanonicalRequest(scope)
	if err != nil {
		t.Fatalf("向量 %s CanonicalRequest() error = %v", vector.Name, err)
	}
	if string(canonical) != vector.CanonicalRequest {
		t.Fatalf("向量 %s 规范请求字节不一致:\ngot  = %q\nwant = %q", vector.Name, canonical, vector.CanonicalRequest)
	}
	secret := e.signingSecrets[vector.SigningKeyID]
	gotSignature := base64.RawURLEncoding.EncodeToString(bffHMAC(secret, canonical))
	if gotSignature != vector.Signature {
		t.Fatalf("向量 %s 签名 = %q; want %q", vector.Name, gotSignature, vector.Signature)
	}
	wire := bffTestRequestEnvelopeJSON{
		Scope: vector.Scope, Purpose: vector.Purpose, IssuedAt: vector.IssuedAt, Nonce: vector.Nonce,
		SigningKeyID: vector.SigningKeyID, Signature: vector.Signature, Encryption: encryption,
	}
	rawEnvelope, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("向量 %s 信封编码失败: %v", vector.Name, err)
	}
	request := httptest.NewRequest(vector.Method, "https://bff.test"+vector.Path, nil)
	request.Header.Set(middleware.BFFV1EnvelopeHeader, string(rawEnvelope))
	if vector.Authorization != "" {
		request.Header.Set("Authorization", vector.Authorization)
	}
	return &bffSignedCall{
		request: request, canonical: canonical, rawEnvelope: string(rawEnvelope),
		binding: middleware.ResponseBinding{
			Method: vector.Method, Path: vector.Path, Scope: vector.Scope, Nonce: vector.Nonce,
			RequestDigest: sha256.Sum256(canonical),
		},
	}
}

// mustLoginVector 经真实登录路由回放固定登录向量并返回成功响应。
func (e *bffTestEnv) mustLoginVector(t *testing.T) (*pb.AdminLoginRsp, bffCallResult) {
	t.Helper()
	vector, exists := e.fixture.Vectors["login_request"]
	if !exists {
		t.Fatalf("fixture 缺少 login_request 向量")
	}
	signed := e.newFixtureSignedCall(t, vector)
	result := e.callSigned(t, signed)
	var rsp pb.AdminLoginRsp
	result.requireTrustedSuccess(t, &rsp)
	return &rsp, result
}

// bffLoginBody 构造给定登录结果 ID 与认证时间的登录请求明文。
func bffLoginBody(t *testing.T, fixture *bffFixture, loginResultID string, authenticatedAt int64) []byte {
	t.Helper()
	return bffJSONPayload(t, map[string]any{
		"tenant_key": fixture.TenantKey, "union_id": fixture.UnionID,
		"login_result_id": loginResultID, "authenticated_at": authenticatedAt,
	})
}

// bffRefreshBody 构造刷新请求明文。
func bffRefreshBody(t *testing.T, refreshToken, attemptID string) []byte {
	t.Helper()
	return bffJSONPayload(t, map[string]string{
		"refresh_token": refreshToken, "refresh_attempt_id": attemptID,
	})
}

// bffOpaqueToken 返回合法的 32 字节随机形状 base64url 无填充合成令牌。
func bffOpaqueToken(fill byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32))
}

// bffVectorScope 把 fixture 向量还原为签名范围（有密文时解码加密体）。
func bffVectorScope(t *testing.T, vector bffVectorFixture) middleware.SigningScope {
	t.Helper()
	scope := middleware.SigningScope{
		Method: vector.Method, Path: vector.Path, Authorization: vector.Authorization,
		Purpose: vector.Purpose, IssuedAt: time.Unix(vector.IssuedAt, 0).UTC(),
		Nonce: vector.Nonce, Scope: vector.Scope, SigningKeyID: vector.SigningKeyID,
	}
	if vector.Ciphertext != "" {
		nonce := bffDecodeBase64URL(t, "向量 "+vector.Name+" encryption nonce", vector.EncryptionNonce)
		ciphertext := bffDecodeBase64URL(t, "向量 "+vector.Name+" ciphertext", vector.Ciphertext)
		scope.Body = &middleware.EncryptedBody{
			KeyID: vector.EncryptionKeyID, Nonce: nonce, Ciphertext: ciphertext,
		}
	}
	return scope
}

// bffFixtureEnvelope 解析响应向量中的绑定摘要与加密体。
func bffFixtureEnvelope(t *testing.T, vector bffVectorFixture) (middleware.ResponseBinding, middleware.ProtectedResponse) {
	t.Helper()
	digest, err := hex.DecodeString(vector.RequestDigest)
	if err != nil || len(digest) != sha256.Size {
		t.Fatalf("响应向量 request_digest 非法: %q, err=%v", vector.RequestDigest, err)
	}
	var requestDigest [sha256.Size]byte
	copy(requestDigest[:], digest)
	binding := middleware.ResponseBinding{
		Method: vector.Method, Path: vector.Path, Scope: vector.Scope, Nonce: vector.Nonce,
		RequestDigest: requestDigest,
	}
	if vector.Ciphertext == "" {
		t.Fatalf("响应向量缺少 ciphertext")
	}
	nonce := bffDecodeBase64URL(t, "响应向量 encryption nonce", vector.EncryptionNonce)
	ciphertext := bffDecodeBase64URL(t, "响应向量 ciphertext", vector.Ciphertext)
	body := &middleware.EncryptedBody{KeyID: vector.EncryptionKeyID, Nonce: nonce, Ciphertext: ciphertext}
	signature := bffDecodeBase64URL(t, "响应向量 signature", vector.Signature)
	return binding, middleware.ProtectedResponse{
		Binding: binding, IssuedAt: time.Unix(vector.IssuedAt, 0).UTC(), Status: vector.Status,
		Body: body, SigningKeyID: vector.SigningKeyID, Signature: signature,
	}
}

// bffFindSession 返回已提交会话副本；不存在时使测试失败。
func (e *bffTestEnv) bffFindSession(t *testing.T, sessionID string) *pb.AdminSessionModel {
	t.Helper()
	session := e.fake.snapshot().sessions[sessionID]
	if session == nil {
		t.Fatalf("会话 %q 不存在", sessionID)
	}
	return session
}

// bffExpireSessionAccess 把指定会话的 Access 窗口推进到过去，用于构造可恢复过期边界。
func (e *bffTestEnv) bffExpireSessionAccess(t *testing.T, sessionID string) {
	t.Helper()
	e.fake.mutate(func(state *bffState) {
		session := state.sessions[sessionID]
		if session == nil {
			t.Fatalf("待过期会话 %q 不存在", sessionID)
		}
		updated := proto.Clone(session).(*pb.AdminSessionModel)
		updated.AccessExpiresAt = e.clock.Now().Add(-time.Second).UnixMicro()
		state.sessions[sessionID] = updated
	})
}

// bffWritePath 返回目标账号绑定整份替换的已注册路径。
func bffWritePath(accountID string) string {
	return admin.BFFBasePath + "/accounts/" + accountID + "/bindings"
}

// bffWritePayload 返回向目标账号新增普通组的绑定整份替换请求。
func bffWritePayload(bindingVersion uint64) map[string]any {
	return map[string]any{
		"binding_version": bindingVersion,
		"add_group_ids":   []string{bffID(105)},
	}
}

// bffRequireOpaqueToken 断言令牌是至少 32 字节的不透明 base64url 无填充值。
func bffRequireOpaqueToken(t *testing.T, label, token string) {
	t.Helper()
	decoded, err := bffDecodeBase64URLStrict(label, token)
	if err != nil || len(decoded) < 32 {
		t.Fatalf("%s = %q 不是至少 32 字节的 base64url 无填充令牌: got len=%d err=%v; want len>=32 err=nil",
			label, token, len(decoded), err)
	}
}

// callWithEnvelopeMutation 修改已签名信封的 JSON 字段后重发，用于篡改与错误处理用例。
func (e *bffTestEnv) callWithEnvelopeMutation(
	t *testing.T,
	signed *bffSignedCall,
	mutate func(*bffTestRequestEnvelopeJSON),
) bffCallResult {
	t.Helper()
	var wire bffTestRequestEnvelopeJSON
	if err := json.Unmarshal([]byte(signed.rawEnvelope), &wire); err != nil {
		t.Fatalf("解析已签名请求信封失败: %v", err)
	}
	mutate(&wire)
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("编码篡改后的请求信封失败: %v", err)
	}
	return e.callWithRawEnvelope(t, signed, string(raw))
}

// callWithRawEnvelope 用原始信封头重发已签名请求，用于字段精确拼写与逻辑重复键拒绝用例。
func (e *bffTestEnv) callWithRawEnvelope(
	t *testing.T,
	signed *bffSignedCall,
	rawEnvelope string,
) bffCallResult {
	t.Helper()
	request := signed.request.Clone(signed.request.Context())
	request.Header.Set(middleware.BFFV1EnvelopeHeader, rawEnvelope)
	recorder := httptest.NewRecorder()
	e.engine.ServeHTTP(recorder, request)
	rawResult := bffRawResult{
		status: recorder.Code, header: recorder.Header(),
		rawBody: append([]byte(nil), recorder.Body.Bytes()...),
	}
	return e.buildCallResult(t, signed, rawResult)
}

// bffFlipCiphertext 翻转信封中密文的一个字节并返回篡改后的信封。
func bffFlipCiphertext(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
	t.Helper()
	if wire.Encryption == nil {
		t.Fatalf("请求信封缺少 encryption")
	}
	ciphertext := bffDecodeBase64URL(t, "请求 encryption.ciphertext", wire.Encryption.Ciphertext)
	if len(ciphertext) == 0 {
		t.Fatalf("请求 encryption.ciphertext 解码长度 = %d; want >0; value=%q",
			len(ciphertext), wire.Encryption.Ciphertext)
	}
	ciphertext[len(ciphertext)-1] ^= 0xff
	wire.Encryption.Ciphertext = base64.RawURLEncoding.EncodeToString(ciphertext)
}

// bffFlipSignature 翻转信封签名的一个字节并返回篡改后的信封。
func bffFlipSignature(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
	t.Helper()
	signature := bffDecodeBase64URL(t, "请求 signature", wire.Signature)
	if len(signature) == 0 {
		t.Fatalf("请求 signature 解码长度 = %d; want >0; value=%q", len(signature), wire.Signature)
	}
	signature[0] ^= 0xff
	wire.Signature = base64.RawURLEncoding.EncodeToString(signature)
}

// Test_BFFVectors_FixedFixturesAndRouteLoginRefresh 回放固定签名/登录/刷新向量与关键成功状态。
func Test_BFFVectors_FixedFixturesAndRouteLoginRefresh(t *testing.T) {
	t.Run("[BR-20/AC-54][BR-24/AC-63] 固定请求与响应向量与生产规范化器一致", func(t *testing.T) {
		env := newBFFTestEnv(t)
		canonicalizer := middleware.NewBFFV1Canonicalizer()
		for _, name := range []string{"login_request", "refresh_request", "me_request"} {
			vector, exists := env.fixture.Vectors[name]
			if !exists {
				t.Fatalf("fixture 缺少向量 %q", name)
			}
			scope := bffVectorScope(t, vector)
			if scope.Body != nil {
				computed, err := bffSealAESGCM(
					env.encryptionSecrets[vector.EncryptionKeyID],
					scope.Body.Nonce, []byte(vector.Plaintext),
				)
				if err != nil || !bytes.Equal(computed, scope.Body.Ciphertext) {
					t.Fatalf("向量 %s 的固定密文与明文不一致: err=%v", name, err)
				}
			}
			got, err := canonicalizer.CanonicalRequest(scope)
			if err != nil {
				t.Fatalf("向量 %s CanonicalRequest() error = %v", name, err)
			}
			if string(got) != vector.CanonicalRequest {
				t.Fatalf("向量 %s 规范请求字节不一致:\ngot  = %q\nwant = %q", name, got, vector.CanonicalRequest)
			}
			gotSignature := base64.RawURLEncoding.EncodeToString(
				bffHMAC(env.signingSecrets[vector.SigningKeyID], got),
			)
			if gotSignature != vector.Signature {
				t.Fatalf("向量 %s 签名 = %q; want %q", name, gotSignature, vector.Signature)
			}
		}

		responseVector, exists := env.fixture.Vectors["response"]
		if !exists {
			t.Fatalf("fixture 缺少 response 向量")
		}
		binding, protected := bffFixtureEnvelope(t, responseVector)
		computedCiphertext, err := bffSealAESGCM(
			env.encryptionSecrets[responseVector.EncryptionKeyID],
			protected.Body.Nonce, []byte(responseVector.Plaintext),
		)
		if err != nil || !bytes.Equal(computedCiphertext, protected.Body.Ciphertext) {
			t.Fatalf("response 向量固定密文与明文不一致: err=%v", err)
		}
		loginVector := env.fixture.Vectors["login_request"]
		loginDigest := sha256.Sum256([]byte(loginVector.CanonicalRequest))
		if hex.EncodeToString(loginDigest[:]) != responseVector.RequestDigest ||
			hex.EncodeToString(loginDigest[:]) != hex.EncodeToString(binding.RequestDigest[:]) {
			t.Fatalf("response 向量 request_digest = %q; want %x", responseVector.RequestDigest, loginDigest)
		}
		got, err := canonicalizer.CanonicalResponse(
			binding, protected.IssuedAt, responseVector.Status, protected.Body,
		)
		if err != nil {
			t.Fatalf("response CanonicalResponse() error = %v", err)
		}
		if string(got) != responseVector.CanonicalReply {
			t.Fatalf("response 规范响应字节不一致:\ngot  = %q\nwant = %q", got, responseVector.CanonicalReply)
		}
		gotSignature := base64.RawURLEncoding.EncodeToString(
			bffHMAC(env.signingSecrets[responseVector.SigningKeyID], got),
		)
		if gotSignature != responseVector.Signature {
			t.Fatalf("response 签名 = %q; want %q", gotSignature, responseVector.Signature)
		}
		status, plaintext, err := env.pipeline.VerifyResponse(binding, protected)
		if err != nil || status != responseVector.Status ||
			!bytes.Equal(plaintext, []byte(responseVector.Plaintext)) {
			t.Fatalf("response 向量经生产管线验证失败: status=%d plaintext=%q err=%v; want status=%d plaintext=%q",
				status, plaintext, err, responseVector.Status, responseVector.Plaintext)
		}
	})

	t.Run("[BR-09/AC-63][BR-20/AC-54] 固定登录向量经真实注册路由建立会话", func(t *testing.T) {
		env := newBFFTestEnv(t)
		vector := env.fixture.Vectors["login_request"]
		signed := env.newFixtureSignedCall(t, vector)
		result := env.callSigned(t, signed)
		var rsp pb.AdminLoginRsp
		result.requireTrustedSuccess(t, &rsp)
		if !result.trusted || result.decoded.protected.SigningKeyID != env.fixture.ActiveSigningKeyID {
			t.Fatalf("响应签名密钥 = %q; want 活跃密钥 %q",
				result.decoded.protected.SigningKeyID, env.fixture.ActiveSigningKeyID)
		}
		digest := sha256.Sum256(signed.canonical)
		if result.decoded.envelope.Method != http.MethodPost ||
			result.decoded.envelope.Path != vector.Path ||
			result.decoded.envelope.Scope != vector.Scope ||
			result.decoded.envelope.Nonce != vector.Nonce ||
			result.decoded.envelope.RequestDigest != hex.EncodeToString(digest[:]) {
			t.Fatalf("响应信封原请求绑定 = %+v; want method=%s path=%s scope=%s nonce=%s digest=%x",
				result.decoded.envelope, vector.Method, vector.Path, vector.Scope, vector.Nonce, digest)
		}
		bffRequireOpaqueToken(t, "access_token", rsp.AccessToken)
		bffRequireOpaqueToken(t, "refresh_token", rsp.RefreshToken)
		if len(rsp.SessionId) != 32 || strings.Trim(rsp.SessionId, "0123456789abcdef") != "" {
			t.Fatalf("session_id = %q; want 32 位小写十六进制", rsp.SessionId)
		}
		now := env.clock.Now()
		if rsp.AccessTokenExpiresAt != now.Add(30*time.Minute).Unix() ||
			rsp.LastQualifiedActivityAt != now.Unix() ||
			rsp.AbsoluteExpiresAt != now.Add(7*24*time.Hour).Unix() {
			t.Fatalf("登录期限 = (access=%d,last=%d,absolute=%d); want (%d,%d,%d)",
				rsp.AccessTokenExpiresAt, rsp.LastQualifiedActivityAt, rsp.AbsoluteExpiresAt,
				now.Add(30*time.Minute).Unix(), now.Unix(), now.Add(7*24*time.Hour).Unix())
		}
		session := env.bffFindSession(t, rsp.SessionId)
		if session.AccountId == "" || session.TenantKey != env.fixture.TenantKey ||
			session.SecurityGeneration != 0 || session.RevokedAt != 0 {
			t.Fatalf("新建会话 = %+v; want 已绑定租户与账号的未吊销初始代次会话", session)
		}
		accessDigest := sha256.Sum256([]byte(rsp.AccessToken))
		refreshDigest := sha256.Sum256([]byte(rsp.RefreshToken))
		if !bytes.Equal(session.CurrentAccessDigest, accessDigest[:]) ||
			!bytes.Equal(session.CurrentRefreshDigest, refreshDigest[:]) {
			t.Fatalf("会话凭证摘要 = (access=%x, refresh=%x); want (access=%x, refresh=%x)",
				session.CurrentAccessDigest, session.CurrentRefreshDigest, accessDigest[:], refreshDigest[:])
		}
		state := env.fake.snapshot()
		account := state.accounts[session.AccountId]
		if account == nil || account.UnionId != env.fixture.UnionID ||
			account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
			account.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Fatalf("登录后的账号 = %+v; want 已核验在职且超管有效的账号", account)
		}
		builtinRelation := bffRelationKey(env.fixture.TenantKey, bffID(104), session.AccountId)
		if state.members[builtinRelation] == nil {
			t.Fatalf("内置超管组绑定缺失: got member=%v; want non-nil; key=%s",
				state.members[builtinRelation], builtinRelation)
		}
		consumption := state.consumptions[bffLoginConsumptionKey(env.fixture.TenantKey, env.fixture.LoginResultID)]
		if consumption == nil || consumption.SessionId != rsp.SessionId ||
			consumption.AuthenticatedAt != int64(vector.IssuedAt)*int64(time.Second)/int64(time.Microsecond) {
			t.Fatalf("登录消费记录 = %+v; want 与固定声明的 login_result_id 与会话绑定", consumption)
		}
	})

	t.Run("[BR-09/AC-63][BR-20/AC-54] 旧签名密钥仍验签且活跃交互更新会话活动", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		env.clock.Advance(2 * time.Second)
		signed := env.newSignedCall(t, bffCallSpec{
			method: http.MethodGet, path: "/bff/v1/me", purpose: "interactive",
			authorization: "Bearer " + loginRsp.AccessToken, signingKeyID: "sign-old",
		})
		result := env.callSigned(t, signed)
		var profile pb.AdminProfileRsp
		result.requireTrustedSuccess(t, &profile)
		session := env.bffFindSession(t, loginRsp.SessionId)
		if profile.AccountId != session.AccountId || profile.UnionId != env.fixture.UnionID {
			t.Fatalf("本人资料 = (account=%q,union=%q); want (%q,%q)",
				profile.AccountId, profile.UnionId, session.AccountId, env.fixture.UnionID)
		}
		if result.decoded.protected.SigningKeyID != env.fixture.ActiveSigningKeyID {
			t.Fatalf("响应签名密钥 = %q; want 活跃密钥 %q",
				result.decoded.protected.SigningKeyID, env.fixture.ActiveSigningKeyID)
		}
		now := env.clock.Now()
		if session.LastQualifiedActivityAt != now.UnixMicro() ||
			session.AccessExpiresAt != now.Add(30*time.Minute).UnixMicro() {
			t.Fatalf("成功 interactive 操作后的会话活动 = (%d,%d); want (%d,%d)",
				session.LastQualifiedActivityAt, session.AccessExpiresAt,
				now.UnixMicro(), now.Add(30*time.Minute).UnixMicro())
		}
	})

	t.Run("[BR-10/AC-28][BR-10/AC-29][BR-10/AC-30] 刷新轮换、同尝试取回、不同尝试拒绝与窗口外重用吊销", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		initialSession := env.bffFindSession(t, loginRsp.SessionId)

		firstAttempt := "refresh-attempt-0001"
		firstCall := env.newSignedCall(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/refresh", purpose: "refresh",
			plaintext:       bffRefreshBody(t, loginRsp.RefreshToken, firstAttempt),
			encryptionKeyID: "enc-old",
		})
		firstResult := env.callSigned(t, firstCall)
		var firstRsp pb.AdminRefreshRsp
		firstResult.requireTrustedSuccess(t, &firstRsp)
		if firstRsp.SessionId != loginRsp.SessionId ||
			firstRsp.RefreshAttemptId != firstAttempt ||
			firstRsp.AccessToken == loginRsp.AccessToken ||
			firstRsp.RefreshToken == loginRsp.RefreshToken {
			t.Fatalf("首次刷新响应 = %+v; want 同会话、同尝试 ID 的新双 Token", &firstRsp)
		}
		if firstRsp.LastQualifiedActivityAt != loginRsp.LastQualifiedActivityAt ||
			firstRsp.AbsoluteExpiresAt != loginRsp.AbsoluteExpiresAt {
			t.Fatalf("刷新改变了活动或绝对期限: got=(%d,%d) want=(%d,%d)",
				firstRsp.LastQualifiedActivityAt, firstRsp.AbsoluteExpiresAt,
				loginRsp.LastQualifiedActivityAt, loginRsp.AbsoluteExpiresAt)
		}
		afterFirst := env.fake.snapshot()
		rotated := env.bffFindSession(t, loginRsp.SessionId)
		if bytes.Equal(rotated.CurrentAccessDigest, initialSession.CurrentAccessDigest) ||
			bytes.Equal(rotated.CurrentRefreshDigest, initialSession.CurrentRefreshDigest) ||
			rotated.RefreshRotatedAt == 0 {
			t.Fatalf("刷新后的会话 = (access=%x, refresh=%x, rotated_at=%d); want access≠%x, refresh≠%x, rotated_at>0",
				rotated.CurrentAccessDigest, rotated.CurrentRefreshDigest, rotated.RefreshRotatedAt,
				initialSession.CurrentAccessDigest, initialSession.CurrentRefreshDigest)
		}
		if len(afterFirst.histories) != 1 || afterFirst.histories[0].SupersededByAttemptId != firstAttempt ||
			len(afterFirst.retries) != 1 {
			t.Fatalf("刷新历史/重试材料 = (histories=%d,retries=%d); want (1,1)",
				len(afterFirst.histories), len(afterFirst.retries))
		}

		replayCall := env.newSignedCall(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/refresh", purpose: "refresh",
			plaintext: bffRefreshBody(t, loginRsp.RefreshToken, firstAttempt),
		})
		replayResult := env.callSigned(t, replayCall)
		var replayed pb.AdminRefreshRsp
		replayResult.requireTrustedSuccess(t, &replayed)
		if replayed.AccessToken != firstRsp.AccessToken || replayed.RefreshToken != firstRsp.RefreshToken ||
			replayed.SessionId != firstRsp.SessionId || replayed.RefreshAttemptId != firstRsp.RefreshAttemptId {
			t.Fatalf("同尝试重试返回不同结果 = %+v; want %+v", &replayed, &firstRsp)
		}
		env.bffRequireStateEqual(t, "同尝试刷新取回", env.fake.snapshot(), afterFirst)

		conflictCall := env.newSignedCall(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/refresh", purpose: "refresh",
			plaintext: bffRefreshBody(t, loginRsp.RefreshToken, "refresh-attempt-0002"),
		})
		conflictResult := env.callSigned(t, conflictCall)
		conflictResult.requireTrustedBusinessError(t, pb.ErrorCode_REFRESH_RETRY_REJECTED, http.StatusConflict)
		env.bffRequireStateEqual(t, "窗口内不同尝试拒绝", env.fake.snapshot(), afterFirst)
		bffRequireAlertKind(t, env.alerts.snapshot(), admin.SessionAlertRefreshRetryConflict)

		env.clock.Advance(4 * time.Second)
		reuseCall := env.newSignedCall(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/refresh", purpose: "refresh",
			plaintext: bffRefreshBody(t, loginRsp.RefreshToken, "refresh-attempt-0003"),
		})
		reuseResult := env.callSigned(t, reuseCall)
		reuseResult.requireTrustedBusinessError(t, pb.ErrorCode_REFRESH_REUSED, http.StatusUnauthorized)
		revoked := env.bffFindSession(t, loginRsp.SessionId)
		if revoked.RevokedAt == 0 || revoked.RevokeReason == "" {
			t.Fatalf("窗口外旧 Refresh 重用后的会话 = (revoked_at=%d, reason=%q); want revoked_at>0 且 reason 非空",
				revoked.RevokedAt, revoked.RevokeReason)
		}
		bffRequireAlertKind(t, env.alerts.snapshot(), admin.SessionAlertRefreshReuse)
		if got, want := len(env.fake.snapshot().sessions), 1; got != want {
			t.Fatalf("重用吊销后的会话数 = %d; want %d（不得影响其他会话或重复创建会话）", got, want)
		}
	})
}

// bffRequireAlertKind 断言安全告警中存在指定稳定类别。
func bffRequireAlertKind(t *testing.T, alerts []admin.SessionSecurityAlert, kind admin.SessionAlertKind) {
	t.Helper()
	for _, alert := range alerts {
		if alert.Kind == kind {
			return
		}
	}
	t.Fatalf("会话安全告警缺少类别 %q; got = %+v", kind, alerts)
}

// bffRequireStateEqual 以当前环境为便捷入口比较已提交状态。
func (e *bffTestEnv) bffRequireStateEqual(t *testing.T, label string, got, want *bffState) {
	t.Helper()
	bffRequireStateEqual(t, label, got, want)
}

// Test_BFFVectors_RejectTamperReplayAndBindResponses 回放篡改、时间窗、重放、Cookie 与响应绑定拒绝。
func Test_BFFVectors_RejectTamperReplayAndBindResponses(t *testing.T) {
	t.Run("[BR-20/AC-54] 篡改密文、签名、Nonce 或作用域均不进入业务", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*testing.T, *bffTestRequestEnvelopeJSON)
		}{
			{name: "篡改密文", mutate: bffFlipCiphertext},
			{name: "篡改签名", mutate: bffFlipSignature},
			{name: "篡改 Nonce", mutate: func(_ *testing.T, wire *bffTestRequestEnvelopeJSON) {
				wire.Nonce = "bff-tampered-nonce"
			}},
			{name: "篡改作用域", mutate: func(_ *testing.T, wire *bffTestRequestEnvelopeJSON) {
				wire.Scope = "gin-admin/bff/v2"
			}},
		}
		for _, tc := range cases {
			t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
				env := newBFFTestEnv(t)
				signed := env.newFixtureSignedCall(t, env.fixture.Vectors["login_request"])
				before := env.fake.snapshot()
				accepted := env.barrier.acceptedClaims()
				result := env.callWithEnvelopeMutation(t, signed, func(wire *bffTestRequestEnvelopeJSON) {
					tc.mutate(t, wire)
				})
				result.requireUntrustedFrameworkError(t, http.StatusBadRequest)
				env.bffRequireStateEqual(t, tc.name, env.fake.snapshot(), before)
				if env.barrier.acceptedClaims() != accepted {
					t.Fatalf("%s: Nonce 占用成功数 = %d; want %d（验签失败不得占用）",
						tc.name, env.barrier.acceptedClaims(), accepted)
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] 大小写字段别名与逻辑重复字段经真实路由拒绝且无副作用", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(string) string
		}{
			{name: "Scope 大小写别名", mutate: func(raw string) string {
				return strings.Replace(raw, `"scope":`, `"Scope":`, 1)
			}},
			{name: "Nonce 大小写别名", mutate: func(raw string) string {
				return strings.Replace(raw, `"nonce":`, `"Nonce":`, 1)
			}},
			{name: "scope 与 Scope 逻辑重复", mutate: func(raw string) string {
				return strings.Replace(raw, `"scope":`, `"Scope":"alias","scope":`, 1)
			}},
			{name: "encryption key_id 大小写别名", mutate: func(raw string) string {
				return strings.Replace(raw, `"key_id":"enc-a"`, `"Key_ID":"enc-a"`, 1)
			}},
			{name: "encryption key_id 与 Key_ID 逻辑重复", mutate: func(raw string) string {
				return strings.Replace(raw, `"key_id":"enc-a"`, `"key_id":"enc-a","Key_ID":"enc-a"`, 1)
			}},
		}
		for _, tc := range cases {
			t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
				env := newBFFTestEnv(t)
				signed := env.newFixtureSignedCall(t, env.fixture.Vectors["login_request"])
				mutated := tc.mutate(signed.rawEnvelope)
				if mutated == signed.rawEnvelope {
					t.Fatalf("%s 变异未生效: got raw=%q; want 与原始信封不同", tc.name, signed.rawEnvelope)
				}
				before := env.fake.snapshot()
				accepted := env.barrier.acceptedClaims()
				result := env.callWithRawEnvelope(t, signed, mutated)
				result.requireUntrustedFrameworkError(t, http.StatusBadRequest)
				env.bffRequireStateEqual(t, tc.name, env.fake.snapshot(), before)
				if got, want := env.barrier.acceptedClaims(), accepted; got != want {
					t.Fatalf("%s: Nonce 成功占用数 got=%d want=%d（字段校验拒绝前不得占用）", tc.name, got, want)
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] base64url 换行注入经真实路由拒绝且无副作用", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*testing.T, *bffTestRequestEnvelopeJSON)
		}{
			{name: "signature 含 LF", mutate: func(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
				t.Helper()
				wire.Signature = wire.Signature[:10] + "\n" + wire.Signature[10:]
			}},
			{name: "signature 含 CRLF", mutate: func(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
				t.Helper()
				wire.Signature = wire.Signature[:10] + "\r\n" + wire.Signature[10:]
			}},
			{name: "encryption.nonce 含 LF", mutate: func(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
				t.Helper()
				if wire.Encryption == nil {
					t.Fatalf("请求信封 encryption = %v; want 非 nil（含 encryption 的登录向量）", wire.Encryption)
				}
				wire.Encryption.Nonce += "\n"
			}},
			{name: "encryption.ciphertext 含 CRLF", mutate: func(t *testing.T, wire *bffTestRequestEnvelopeJSON) {
				t.Helper()
				if wire.Encryption == nil {
					t.Fatalf("请求信封 encryption = %v; want 非 nil（含 encryption 的登录向量）", wire.Encryption)
				}
				wire.Encryption.Ciphertext += "\r\n"
			}},
		}
		for _, tc := range cases {
			t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
				env := newBFFTestEnv(t)
				signed := env.newFixtureSignedCall(t, env.fixture.Vectors["login_request"])
				before := env.fake.snapshot()
				accepted := env.barrier.acceptedClaims()
				result := env.callWithEnvelopeMutation(t, signed, func(wire *bffTestRequestEnvelopeJSON) {
					tc.mutate(t, wire)
				})
				result.requireUntrustedFrameworkError(t, http.StatusBadRequest)
				env.bffRequireStateEqual(t, tc.name, env.fake.snapshot(), before)
				if got, want := env.barrier.acceptedClaims(), accepted; got != want {
					t.Fatalf("%s: Nonce 成功占用数 got=%d want=%d（base64url 校验拒绝前不得占用）", tc.name, got, want)
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] 请求有效时间窗含边界且越界拒绝不进入业务", func(t *testing.T) {
		cases := []struct {
			name   string
			delta  time.Duration
			wantOK bool
		}{
			{name: "恰好提前 60 秒仍有效", delta: -60 * time.Second, wantOK: true},
			{name: "提前 61 秒越界拒绝", delta: -61 * time.Second, wantOK: false},
			{name: "恰好推后 60 秒仍有效", delta: 60 * time.Second, wantOK: true},
			{name: "推后 61 秒越界拒绝", delta: 61 * time.Second, wantOK: false},
		}
		for _, tc := range cases {
			t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
				env := newBFFTestEnv(t)
				now := env.clock.Now()
				body := bffLoginBody(t, env.fixture, "login-result-window-"+strings.ReplaceAll(tc.name, " ", "-"), now.Unix())
				signed := env.newSignedCall(t, bffCallSpec{
					method: http.MethodPost, path: "/bff/v1/login", purpose: "login",
					issuedAt: now.Add(tc.delta), plaintext: body,
				})
				before := env.fake.snapshot()
				result := env.callSigned(t, signed)
				if tc.wantOK {
					var rsp pb.AdminLoginRsp
					result.requireTrustedSuccess(t, &rsp)
					if rsp.SessionId == "" {
						t.Fatalf("边界内登录 session_id = %q; want 非空 32 位小写十六进制", rsp.SessionId)
					}
					return
				}
				result.requireUntrustedFrameworkError(t, http.StatusBadRequest)
				env.bffRequireStateEqual(t, tc.name, env.fake.snapshot(), before)
				if len(env.fake.snapshot().sessions) != 0 {
					t.Fatalf("%s: 越界请求后的会话数 = %d; want 0", tc.name, len(env.fake.snapshot().sessions))
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] 重放同一 Nonce 被拒且无业务副作用", func(t *testing.T) {
		env := newBFFTestEnv(t)
		vector := env.fixture.Vectors["login_request"]
		firstSigned := env.newFixtureSignedCall(t, vector)
		firstResult := env.callSigned(t, firstSigned)
		var loginRsp pb.AdminLoginRsp
		firstResult.requireTrustedSuccess(t, &loginRsp)
		before := env.fake.snapshot()
		accepted := env.barrier.acceptedClaims()
		secondSigned := env.newFixtureSignedCall(t, vector)
		secondResult := env.callSigned(t, secondSigned)
		secondResult.requireUntrustedFrameworkError(t, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "重放", env.fake.snapshot(), before)
		if env.barrier.acceptedClaims() != accepted {
			t.Fatalf("重放后成功占用 Nonce 数 = %d; want %d", env.barrier.acceptedClaims(), accepted)
		}
	})

	t.Run("[BR-09/AC-53][BR-20/AC-54] 仅携带 Cookie 的请求不认证且不进入业务", func(t *testing.T) {
		env := newBFFTestEnv(t)
		before := env.fake.snapshot()
		request := httptest.NewRequest(http.MethodGet, "https://bff.test/bff/v1/me", nil)
		request.Header.Set("Cookie", "access_token="+bffOpaqueToken(0x55))
		recorder := httptest.NewRecorder()
		env.engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("Cookie-only 请求 HTTP 状态 = %d; want 400; body=%s", recorder.Code, recorder.Body.String())
		}
		var envelope bffPublicError
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("Cookie-only 响应不是框架错误信封: %v; body=%s", err, recorder.Body.String())
		}
		if envelope.Code != int32(packet.ErrorCode_UNKNOWN) || envelope.Msg == "" {
			t.Fatalf("Cookie-only 错误 = (code=%d,msg=%q); want (code=%d,msg非空)",
				envelope.Code, envelope.Msg, int32(packet.ErrorCode_UNKNOWN))
		}
		env.bffRequireStateEqual(t, "Cookie-only", env.fake.snapshot(), before)
	})

	t.Run("[BR-20/AC-55] 响应只接纳原请求绑定且篡改或过期响应不使用明文", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp, loginResult := env.mustLoginVector(t)
		if loginResult.decoded.envelope.Method != http.MethodPost ||
			loginResult.decoded.envelope.Path != "/bff/v1/login" ||
			loginResult.decoded.envelope.Scope != env.fixture.Scope ||
			loginResult.decoded.envelope.Nonce != env.fixture.Vectors["login_request"].Nonce {
			t.Fatalf("登录响应信封绑定字段 = (method=%q,path=%q,scope=%q,nonce=%q); want (%q,%q,%q,%q)",
				loginResult.decoded.envelope.Method, loginResult.decoded.envelope.Path,
				loginResult.decoded.envelope.Scope, loginResult.decoded.envelope.Nonce,
				http.MethodPost, "/bff/v1/login", env.fixture.Scope,
				env.fixture.Vectors["login_request"].Nonce)
		}
		original := loginResult.binding
		if loginResult.decoded.envelope.RequestDigest != hex.EncodeToString(original.RequestDigest[:]) {
			t.Fatalf("响应 request_digest = %q; want %x",
				loginResult.decoded.envelope.RequestDigest, original.RequestDigest)
		}
		wrongBinding := original
		wrongBinding.Nonce = "another-request-nonce"
		if status, plaintext, err := env.pipeline.VerifyResponse(wrongBinding, loginResult.decoded.protected); err == nil ||
			status != 0 || len(plaintext) != 0 {
			t.Fatalf("错误原请求绑定验证 = (%d,%q,%v); want (0,空,非 nil 错误)", status, plaintext, err)
		}

		tamperedSignature := loginResult.decoded.protected
		tamperedSignature.Signature = append([]byte(nil), loginResult.decoded.protected.Signature...)
		tamperedSignature.Signature[0] ^= 0xff
		if status, plaintext, err := env.pipeline.VerifyResponse(original, tamperedSignature); err == nil ||
			status != 0 || len(plaintext) != 0 {
			t.Fatalf("篡改响应签名验证 = (%d,%q,%v); want (0,空,非 nil 错误)", status, plaintext, err)
		}

		tamperedBody := loginResult.decoded.protected
		tamperedBody.Body = &middleware.EncryptedBody{
			KeyID:      loginResult.decoded.protected.Body.KeyID,
			Nonce:      append([]byte(nil), loginResult.decoded.protected.Body.Nonce...),
			Ciphertext: append([]byte(nil), loginResult.decoded.protected.Body.Ciphertext...),
		}
		tamperedBody.Body.Ciphertext[len(tamperedBody.Body.Ciphertext)-1] ^= 0xff
		if status, plaintext, err := env.pipeline.VerifyResponse(original, tamperedBody); err == nil ||
			status != 0 || len(plaintext) != 0 || !strings.Contains(err.Error(), "签名不匹配") {
			t.Fatalf("篡改响应密文验证 = (status=%d,plaintext=%q,err=%v); want (0,空,err含签名不匹配且在解密前拒绝)",
				status, plaintext, err)
		}

		meResult := env.callSpec(t, bffCallSpec{
			method: http.MethodGet, path: "/bff/v1/me", purpose: "interactive",
			authorization: "Bearer " + loginRsp.AccessToken,
		})
		meResult.requireTrustedSuccess(t, nil)
		if _, _, err := env.pipeline.VerifyResponse(loginResult.binding, meResult.decoded.protected); err == nil {
			t.Fatalf("不同原请求的响应被错误接纳: got login nonce=%q vs me nonce=%q; want 验证返回绑定错误",
				loginResult.binding.Nonce, meResult.binding.Nonce)
		}
		if _, _, err := env.pipeline.VerifyResponse(meResult.binding, loginResult.decoded.protected); err == nil {
			t.Fatalf("响应被另一原请求错误接纳: got me nonce=%q vs login nonce=%q; want 验证返回绑定错误",
				meResult.binding.Nonce, loginResult.binding.Nonce)
		}

		env.clock.Advance(61 * time.Second)
		if status, plaintext, err := env.pipeline.VerifyResponse(original, loginResult.decoded.protected); err == nil ||
			status != 0 || len(plaintext) != 0 || !strings.Contains(err.Error(), "有效时间窗") {
			t.Fatalf("过期响应验证 = (%d,%q,%v); want 时间窗拒绝且无明文", status, plaintext, err)
		}
	})
}

// bffRetryOutcome 是样例 BFF 对一次管理写入结果的保守分类。
type bffRetryOutcome string

const (
	bffOutcomeSuccess            bffRetryOutcome = "success"
	bffOutcomeRejected           bffRetryOutcome = "rejected"
	bffOutcomeUnknown            bffRetryOutcome = "unknown"
	bffOutcomeRefreshFailed      bffRetryOutcome = "refresh_failed"
	bffOutcomeSuccessAfterRetry  bffRetryOutcome = "success_after_retry"
	bffOutcomeRetryExhausted     bffRetryOutcome = "retry_exhausted"
	bffOutcomeRejectedAfterRetry bffRetryOutcome = "rejected_after_retry"
	bffOutcomeUnknownAfterRetry  bffRetryOutcome = "unknown_after_retry"
)

// bffRetryClient 是样例/文档中的 BFF 重试策略实现，不是生产 BFF 服务：
// 仅对已验签响应中的 TOKEN_EXPIRED 刷新一次并补发一次；未知结果和普通拒绝一律不自动补发。
type bffRetryClient struct {
	t               *testing.T
	env             *bffTestEnv
	accessToken     string
	refreshToken    string
	refreshSequence int
	writes          int
	refreshes       int
	lastResult      bffCallResult
	lastStatus      int
	lastCode        int32
	corruptResponse func([]byte) []byte
	afterFirstWrite func()
	beforeReplay    func()
}

// newBFFRetryClient 以登录结果初始化样例 BFF 客户端。
func newBFFRetryClient(t *testing.T, env *bffTestEnv, rsp *pb.AdminLoginRsp) *bffRetryClient {
	return &bffRetryClient{
		t: t, env: env, accessToken: rsp.AccessToken, refreshToken: rsp.RefreshToken,
	}
}

// call 发送一条已签名的 BFF 调用并记录最近结果，不计入写入/刷新计数。
func (c *bffRetryClient) call(
	method, path, purpose string,
	payload any,
) bffCallResult {
	c.t.Helper()
	var plaintext []byte
	if payload != nil {
		plaintext = bffJSONPayload(c.t, payload)
	}
	signed := c.env.newSignedCall(c.t, bffCallSpec{
		method: method, path: path, purpose: purpose,
		authorization: "Bearer " + c.accessToken, plaintext: plaintext,
	})
	raw := c.env.sendSigned(c.t, signed)
	if c.corruptResponse != nil {
		raw.rawBody = c.corruptResponse(raw.rawBody)
	}
	result := c.env.buildCallResult(c.t, signed, raw)
	c.lastResult = result
	c.lastStatus = result.status
	c.lastCode = 0
	if result.trusted {
		code, _ := result.publicError(c.t)
		c.lastCode = code
	}
	return result
}

// sendWrite 记录一次管理写入尝试并发送 interactive 请求。
func (c *bffRetryClient) sendWrite(method, path string, payload any) bffCallResult {
	c.t.Helper()
	c.writes++
	return c.call(method, path, "interactive", payload)
}

// refresh 使用当前托管 Refresh Token 与独立尝试 ID 刷新一次；成功时更新托管双 Token。
func (c *bffRetryClient) refresh() bool {
	c.t.Helper()
	c.refreshes++
	c.refreshSequence++
	attemptID := fmt.Sprintf("bff-retry-refresh-%04d", c.refreshSequence)
	result := c.call(http.MethodPost, "/bff/v1/refresh", "refresh", map[string]string{
		"refresh_token": c.refreshToken, "refresh_attempt_id": attemptID,
	})
	if !result.trusted || result.status != http.StatusOK {
		return false
	}
	var rsp pb.AdminRefreshRsp
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(result.decoded.plaintext, &rsp); err != nil {
		return false
	}
	if rsp.AccessToken == "" || rsp.RefreshToken == "" {
		return false
	}
	c.accessToken = rsp.AccessToken
	c.refreshToken = rsp.RefreshToken
	return true
}

// write 对一次管理写入实施保守重试策略：仅在可信 TOKEN_EXPIRED 时刷新并补发一次。
func (c *bffRetryClient) write(method, path string, payload any) bffRetryOutcome {
	c.t.Helper()
	first := c.sendWrite(method, path, payload)
	if c.afterFirstWrite != nil {
		c.afterFirstWrite()
	}
	if !first.trusted {
		return bffOutcomeUnknown
	}
	if first.status == http.StatusOK {
		return bffOutcomeSuccess
	}
	code, _ := first.publicError(c.t)
	if code != int32(pb.ErrorCode_TOKEN_EXPIRED) {
		return bffOutcomeRejected
	}
	if !c.refresh() {
		return bffOutcomeRefreshFailed
	}
	if c.beforeReplay != nil {
		c.beforeReplay()
	}
	replay := c.sendWrite(method, path, payload)
	if !replay.trusted {
		return bffOutcomeUnknownAfterRetry
	}
	if replay.status == http.StatusOK {
		return bffOutcomeSuccessAfterRetry
	}
	replayCode, _ := replay.publicError(c.t)
	if replayCode == int32(pb.ErrorCode_TOKEN_EXPIRED) {
		return bffOutcomeRetryExhausted
	}
	return bffOutcomeRejectedAfterRetry
}

// bffCorruptResponseSignature 翻转受保护响应信封的签名，用于模拟不可信响应。
func bffCorruptResponseSignature(raw []byte) []byte {
	var wire bffTestResponseEnvelopeJSON
	if err := json.Unmarshal(raw, &wire); err != nil || wire.Signature == "" {
		return raw
	}
	signature, err := bffDecodeBase64URLStrict("响应 signature", wire.Signature)
	if err != nil || len(signature) == 0 {
		return raw
	}
	signature[0] ^= 0xff
	wire.Signature = base64.RawURLEncoding.EncodeToString(signature)
	corrupted, err := json.Marshal(wire)
	if err != nil {
		return raw
	}
	return corrupted
}

// newBFFWriteTestEnv 创建预置目标账号的可写测试环境。
func newBFFWriteTestEnv(t *testing.T) (*bffTestEnv, string) {
	t.Helper()
	env := newBFFTestEnv(t)
	targetID := bffSeedTargetAccount(env.fake.state, env.fixture.TenantKey, env.clock.Now())
	return env, targetID
}

// Test_WriteRetryContract_TokenExpiredOnlyAndUnknownNoRetry 验证 BFF 写入重试与未知结果边界。
func Test_WriteRetryContract_TokenExpiredOnlyAndUnknownNoRetry(t *testing.T) {
	t.Run("[BR-09/AC-23][BR-11/AC-31] 可信 TOKEN_EXPIRED 未执行后刷新并补发一次成功", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		env.bffExpireSessionAccess(t, loginRsp.SessionId)
		before := env.fake.snapshot()
		client := newBFFRetryClient(t, env, loginRsp)
		var firstState *bffState
		var firstStatus int
		var firstCode int32
		client.afterFirstWrite = func() {
			firstState = env.fake.snapshot()
			firstStatus = client.lastStatus
			firstCode = client.lastCode
		}
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeSuccessAfterRetry {
			t.Fatalf("写入重试结果 = %q; want %q; lastStatus=%d lastCode=%d err=%v",
				outcome, bffOutcomeSuccessAfterRetry, client.lastStatus, client.lastCode, client.lastResult.decodeErr)
		}
		if firstStatus != http.StatusUnauthorized || firstCode != int32(pb.ErrorCode_TOKEN_EXPIRED) {
			t.Fatalf("首次写入结果 = (%d,%d); want (401,%d)", firstStatus, firstCode, pb.ErrorCode_TOKEN_EXPIRED)
		}
		env.bffRequireStateEqual(t, "TOKEN_EXPIRED 首次请求未执行", firstState, before)
		if client.writes != 2 || client.refreshes != 1 {
			t.Fatalf("写入次数 = %d, 刷新次数 = %d; want 2, 1", client.writes, client.refreshes)
		}
		after := env.fake.snapshot()
		target := after.accounts[targetID]
		if target == nil || target.BindingVersion != 2 {
			t.Fatalf("目标账号绑定版本 = %+v; want 2（首次未执行，仅补发生效）", target)
		}
		relationKey := bffRelationKey(env.fixture.TenantKey, bffID(105), targetID)
		if after.members[relationKey] == nil {
			t.Fatalf("补发成功后的普通组绑定缺失: got member=%v; want non-nil; key=%s",
				after.members[relationKey], relationKey)
		}
		if len(after.audits) != len(before.audits)+1 {
			t.Fatalf("成功写入审计数增量 = %d; want 1", len(after.audits)-len(before.audits))
		}
		var bindingsRsp pb.AdminReplaceAccountBindingsRsp
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(
			client.lastResult.decoded.plaintext, &bindingsRsp,
		); err != nil {
			t.Fatalf("解析补发成功响应失败: %v", err)
		}
		if bindingsRsp.BindingVersion != 2 {
			t.Fatalf("补发成功响应 binding_version = %d; want 2", bindingsRsp.BindingVersion)
		}
	})

	t.Run("[BR-11/AC-32] 响应验签失败属于结果不明且不刷新不补发", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		before := env.fake.snapshot()
		client := newBFFRetryClient(t, env, loginRsp)
		client.corruptResponse = bffCorruptResponseSignature
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeUnknown {
			t.Fatalf("响应验签失败结果分类 = %q; want %q", outcome, bffOutcomeUnknown)
		}
		if client.writes != 1 || client.refreshes != 0 {
			t.Fatalf("未知结果后写入次数 = %d, 刷新次数 = %d; want 1, 0", client.writes, client.refreshes)
		}
		if client.lastResult.trusted || client.lastResult.decodeErr == nil {
			t.Fatalf("篡改响应的受保护验证 = (trusted=%v, err=%v); want (trusted=false, err≠nil)",
				client.lastResult.trusted, client.lastResult.decodeErr)
		}
		after := env.fake.snapshot()
		if after.accounts[targetID].BindingVersion != 2 {
			t.Fatalf("首次写入实际已执行，目标绑定版本 = %d; want 2（未知结果不得当作未执行）",
				after.accounts[targetID].BindingVersion)
		}
		relationKey := bffRelationKey(env.fixture.TenantKey, bffID(105), targetID)
		if after.members[relationKey] == nil {
			t.Fatalf("未知结果场景首次写入的绑定副作用缺失: got member=%v; want non-nil; key=%s",
				after.members[relationKey], relationKey)
		}
		if len(after.audits) != len(before.audits)+1 {
			t.Fatalf("未知结果场景首次写入审计增量 = %d; want 1", len(after.audits)-len(before.audits))
		}
	})

	t.Run("[BR-11/AC-32][BR-09/AC-23] 普通 401 拒绝不触发刷新与补发", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		before := env.fake.snapshot()
		client := newBFFRetryClient(t, env, loginRsp)
		client.accessToken = bffOpaqueToken(0x77)
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeRejected {
			t.Fatalf("普通 401 结果分类 = %q; want %q", outcome, bffOutcomeRejected)
		}
		if client.writes != 1 || client.refreshes != 0 {
			t.Fatalf("普通 401 后写入次数 = %d, 刷新次数 = %d; want 1, 0", client.writes, client.refreshes)
		}
		if client.lastStatus != http.StatusUnauthorized || client.lastCode != int32(pb.ErrorCode_INVALID_CREDENTIAL) {
			t.Fatalf("普通 401 = (%d,%d); want (401,%d)",
				client.lastStatus, client.lastCode, pb.ErrorCode_INVALID_CREDENTIAL)
		}
		env.bffRequireStateEqual(t, "普通 401 不执行写入", env.fake.snapshot(), before)
	})

	t.Run("[BR-11/AC-31] 只允许一次补发，补发再次 TOKEN_EXPIRED 后停止", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		env.bffExpireSessionAccess(t, loginRsp.SessionId)
		client := newBFFRetryClient(t, env, loginRsp)
		client.beforeReplay = func() {
			env.bffExpireSessionAccess(t, loginRsp.SessionId)
		}
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeRetryExhausted {
			t.Fatalf("二次 TOKEN_EXPIRED 结果分类 = %q; want %q", outcome, bffOutcomeRetryExhausted)
		}
		if client.writes != 2 || client.refreshes != 1 {
			t.Fatalf("写入次数 = %d, 刷新次数 = %d; want 2, 1（不得二次补发）", client.writes, client.refreshes)
		}
		if client.lastStatus != http.StatusUnauthorized || client.lastCode != int32(pb.ErrorCode_TOKEN_EXPIRED) {
			t.Fatalf("二次 TOKEN_EXPIRED = (%d,%d); want (401,%d)",
				client.lastStatus, client.lastCode, pb.ErrorCode_TOKEN_EXPIRED)
		}
		after := env.fake.snapshot()
		relationKey := bffRelationKey(env.fixture.TenantKey, bffID(105), targetID)
		if after.accounts[targetID].BindingVersion != 1 || after.members[relationKey] != nil {
			t.Fatalf("补发停止后的目标绑定 = (binding_version=%d, member=%v); want (1, nil)",
				after.accounts[targetID].BindingVersion, after.members[relationKey])
		}
	})

	t.Run("[BR-11/AC-31][BR-17/AC-46] 补发仍重新接受实时版本裁决", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		env.bffExpireSessionAccess(t, loginRsp.SessionId)
		client := newBFFRetryClient(t, env, loginRsp)
		auditsBeforeReplay := 0
		client.beforeReplay = func() {
			env.fake.mutate(func(state *bffState) {
				auditsBeforeReplay = len(state.audits)
				account := proto.Clone(state.accounts[targetID]).(*pb.AdminAccountModel)
				account.BindingVersion = 2
				state.accounts[targetID] = account
			})
		}
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeRejectedAfterRetry {
			t.Fatalf("补发版本冲突分类 = %q; want %q", outcome, bffOutcomeRejectedAfterRetry)
		}
		if client.writes != 2 || client.refreshes != 1 {
			t.Fatalf("写入次数 = %d, 刷新次数 = %d; want 2, 1", client.writes, client.refreshes)
		}
		if client.lastStatus != http.StatusConflict || client.lastCode != int32(pb.ErrorCode_VERSION_CONFLICT) {
			t.Fatalf("补发版本冲突 = (%d,%d); want (409,%d)",
				client.lastStatus, client.lastCode, pb.ErrorCode_VERSION_CONFLICT)
		}
		after := env.fake.snapshot()
		relationKey := bffRelationKey(env.fixture.TenantKey, bffID(105), targetID)
		if after.accounts[targetID].BindingVersion != 2 || after.members[relationKey] != nil {
			t.Fatalf("版本冲突后的目标绑定 = (binding_version=%d, member=%v); want (2, nil)",
				after.accounts[targetID].BindingVersion, after.members[relationKey])
		}
		if len(after.audits) != auditsBeforeReplay {
			t.Fatalf("版本冲突后新增了成功审计: got=%d want=%d", len(after.audits), auditsBeforeReplay)
		}
	})

	t.Run("[BR-11/AC-31][BR-12/AC-33] 补发仍重新接受实时权限裁决", func(t *testing.T) {
		env, targetID := newBFFWriteTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		env.bffExpireSessionAccess(t, loginRsp.SessionId)
		session := env.bffFindSession(t, loginRsp.SessionId)
		client := newBFFRetryClient(t, env, loginRsp)
		auditsBeforeRevocation := 0
		client.beforeReplay = func() {
			env.fake.mutate(func(state *bffState) {
				auditsBeforeRevocation = len(state.audits)
				account := proto.Clone(state.accounts[session.AccountId]).(*pb.AdminAccountModel)
				account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE
				state.accounts[account.Id] = account
			})
		}
		outcome := client.write(http.MethodPut, bffWritePath(targetID), bffWritePayload(1))
		if outcome != bffOutcomeRejectedAfterRetry {
			t.Fatalf("权限撤回后补发分类 = %q; want %q; lastStatus=%d lastCode=%d err=%v",
				outcome, bffOutcomeRejectedAfterRetry, client.lastStatus, client.lastCode, client.lastResult.decodeErr)
		}
		if client.writes != 2 || client.refreshes != 1 {
			t.Fatalf("权限撤回场景写入次数 = %d, 刷新次数 = %d; want 2, 1", client.writes, client.refreshes)
		}
		if client.lastStatus != http.StatusForbidden || client.lastCode != int32(pb.ErrorCode_FORBIDDEN) {
			t.Fatalf("权限撤回后补发 = (status=%d,code=%d); want (403,%d)",
				client.lastStatus, client.lastCode, pb.ErrorCode_FORBIDDEN)
		}
		after := env.fake.snapshot()
		relationKey := bffRelationKey(env.fixture.TenantKey, bffID(105), targetID)
		if after.accounts[targetID].BindingVersion != 1 || after.members[relationKey] != nil {
			t.Fatalf("权限拒绝后目标绑定被修改: got binding_version=%d member=%v; want binding_version=1 member=nil",
				after.accounts[targetID].BindingVersion, after.members[relationKey])
		}
		if len(after.audits) != auditsBeforeRevocation {
			t.Fatalf("权限拒绝后新增成功审计: got=%d want=%d", len(after.audits), auditsBeforeRevocation)
		}
		if after.accounts[session.AccountId].SuperAdminState !=
			pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			t.Fatalf("操作人超管资格 = %v; want INELIGIBLE（权限撤回前置条件）",
				after.accounts[session.AccountId].SuperAdminState)
		}
	})
}

// bffEvidenceRow 构造一条指定代次的安全恢复证据。
func bffEvidenceRow(
	tenant string,
	kind pb.AdminSecuritySubjectType,
	subjectID string,
	generation uint64,
	acceptsTraffic, rejectsOldCredentials, canReverifyQualification bool,
	at time.Time,
) *pb.AdminSecurityEvidenceModel {
	micros := at.UnixMicro()
	return &pb.AdminSecurityEvidenceModel{
		TenantKey: tenant, SubjectType: kind, SubjectId: subjectID,
		SecurityGeneration: generation, AcceptsTraffic: acceptsTraffic,
		RejectsOldCredentials:    rejectsOldCredentials,
		CanReverifyQualification: canReverifyQualification,
		ObservedAt:               micros, CreatedAt: micros, UpdatedAt: micros,
	}
}

// bffCompleteRecoveryEvidence 返回唯一写端与全部条件完备的接流量实例证据。
func bffCompleteRecoveryEvidence(
	tenant string,
	generation uint64,
	at time.Time,
) []*pb.AdminSecurityEvidenceModel {
	return []*pb.AdminSecurityEvidenceModel{
		bffEvidenceRow(tenant, pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
			"writer-bff-test", generation, false, false, false, at),
		bffEvidenceRow(tenant, pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			"instance-bff-test", generation, true, true, true, at),
	}
}

// setRecoveryEvidence 用给定证据集合覆盖已提交恢复证据，用于构造恢复条件变化。
func setRecoveryEvidence(t *testing.T, env *bffTestEnv, rows []*pb.AdminSecurityEvidenceModel) {
	t.Helper()
	env.fake.mutate(func(state *bffState) {
		state.securityEvidence = make(map[string]*pb.AdminSecurityEvidenceModel, len(rows))
		for _, row := range rows {
			state.securityEvidence[bffEvidenceKey(row.SubjectType, row.SubjectId)] =
				proto.Clone(row).(*pb.AdminSecurityEvidenceModel)
		}
	})
}

// switchSecurityGeneration 模拟安全门代次切换：写入关闭边界、证据并切换写端回执代次。
func switchSecurityGeneration(
	t *testing.T,
	env *bffTestEnv,
	generation uint64,
	closedAt time.Time,
	evidence []*pb.AdminSecurityEvidenceModel,
) {
	t.Helper()
	micros := closedAt.UnixMicro()
	env.fake.mutate(func(state *bffState) {
		state.securityStates[env.fixture.TenantKey] = &pb.AdminSecurityStateModel{
			TenantKey: env.fixture.TenantKey, SecurityGeneration: generation,
			ClosedAt: micros, CreatedAt: micros, UpdatedAt: micros,
		}
	})
	setRecoveryEvidence(t, env, evidence)
	env.barrier.setGeneration(fmt.Sprintf("%d", generation))
}

// bffRecoveryAccessCall 用给定访问凭证发送 interactive 的 GET /me 调用。
func (e *bffTestEnv) bffRecoveryAccessCall(t *testing.T, accessToken string) bffCallResult {
	t.Helper()
	return e.callSpec(t, bffCallSpec{
		method: http.MethodGet, path: "/bff/v1/me", purpose: "interactive",
		authorization: "Bearer " + accessToken,
	})
}

// bffRecoveryRefreshCall 用给定 Refresh Token 与尝试 ID 发送刷新调用。
func (e *bffTestEnv) bffRecoveryRefreshCall(
	t *testing.T,
	refreshToken, attemptID string,
) bffCallResult {
	t.Helper()
	return e.callSpec(t, bffCallSpec{
		method: http.MethodPost, path: "/bff/v1/refresh", purpose: "refresh",
		plaintext: bffRefreshBody(t, refreshToken, attemptID),
	})
}

// Test_RecoveryContract_SecurityUnavailableRejectsAccessAndRefresh 验证安全状态不可信时访问与刷新都暂拒。
func Test_RecoveryContract_SecurityUnavailableRejectsAccessAndRefresh(t *testing.T) {
	t.Run("[BR-19/AC-50] 安全门关闭且证据不完整时受保护访问与刷新均暂拒且无副作用", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		switchSecurityGeneration(t, env, 1, env.clock.Now(), nil)
		before := env.fake.snapshot()

		accessResult := env.bffRecoveryAccessCall(t, loginRsp.AccessToken)
		accessResult.requireUntrustedFrameworkError(t, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "安全不可用访问", env.fake.snapshot(), before)

		refreshResult := env.bffRecoveryRefreshCall(t, loginRsp.RefreshToken, "recovery-refresh-0001")
		refreshResult.requireUntrustedFrameworkError(t, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "安全不可用刷新", env.fake.snapshot(), before)

		oldDeclarationBody := bffLoginBody(t, env.fixture, "login-result-recovery-old", env.clock.Now().Unix())
		loginResult := env.callSpec(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/login", purpose: "login",
			plaintext: oldDeclarationBody,
		})
		loginResult.requireUntrustedFrameworkError(t, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "安全不可用旧登录声明", env.fake.snapshot(), before)
		if len(env.fake.snapshot().sessions) != 1 {
			t.Fatalf("安全不可用时的会话数 = %d（含既有 session_id=%q）; want 1",
				len(env.fake.snapshot().sessions), loginRsp.SessionId)
		}
	})
}

// Test_RecoveryContract_IncompleteEvidenceKeepsClosed 验证恢复证据不完整时门保持关闭。
func Test_RecoveryContract_IncompleteEvidenceKeepsClosed(t *testing.T) {
	t.Run("[BR-19/AC-52] 恢复证据缺写端、实例、旧凭证拒绝或重新核验能力均拒绝", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp, _ := env.mustLoginVector(t)
		closedAt := env.clock.Now()
		writer := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
			"writer-bff-test", 1, false, false, false, closedAt)
		completeInstance := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			"instance-bff-test", 1, true, true, true, closedAt)
		missingOldRejection := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			"instance-bff-test", 1, true, false, true, closedAt)
		missingReverify := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			"instance-bff-test", 1, true, true, false, closedAt)
		wrongGenerationWriter := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
			"writer-bff-test", 0, false, false, false, closedAt)
		wrongGenerationInstance := bffEvidenceRow(env.fixture.TenantKey,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			"instance-bff-test", 0, true, true, true, closedAt)
		cases := []struct {
			name string
			rows []*pb.AdminSecurityEvidenceModel
		}{
			{name: "缺少可接流量实例", rows: []*pb.AdminSecurityEvidenceModel{writer}},
			{name: "实例未证明拒绝旧凭证", rows: []*pb.AdminSecurityEvidenceModel{writer, missingOldRejection}},
			{name: "实例未证明可重新核验资格", rows: []*pb.AdminSecurityEvidenceModel{writer, missingReverify}},
			{name: "证据代次不匹配", rows: []*pb.AdminSecurityEvidenceModel{wrongGenerationWriter, wrongGenerationInstance}},
			{name: "缺少写端证据", rows: []*pb.AdminSecurityEvidenceModel{completeInstance}},
		}
		switchSecurityGeneration(t, env, 1, closedAt, nil)
		for _, tc := range cases {
			t.Run("[BR-19/AC-52] "+tc.name, func(t *testing.T) {
				setRecoveryEvidence(t, env, tc.rows)
				before := env.fake.snapshot()
				result := env.bffRecoveryAccessCall(t, loginRsp.AccessToken)
				result.requireUntrustedFrameworkError(t, http.StatusServiceUnavailable)
				env.bffRequireStateEqual(t, tc.name, env.fake.snapshot(), before)
			})
		}
		setRecoveryEvidence(t, env, bffCompleteRecoveryEvidence(env.fixture.TenantKey, 1, closedAt))
		before := env.fake.snapshot()
		oldSession := env.bffRecoveryAccessCall(t, loginRsp.AccessToken)
		oldSession.requireTrustedBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "证据完备但旧代次会话仍拒绝", env.fake.snapshot(), before)
	})
}

// Test_RecoveryContract_NewGenerationRejectsOldCredentialsAndAllowsNewLogin 验证切换后的恢复边界。
func Test_RecoveryContract_NewGenerationRejectsOldCredentialsAndAllowsNewLogin(t *testing.T) {
	t.Run("[BR-19/AC-51][BR-19/AC-52] 旧会话与旧声明不能恢复，证据完整后的新声明可建立新代次会话", func(t *testing.T) {
		env := newBFFTestEnv(t)
		loginRsp0, _ := env.mustLoginVector(t)
		closedAt := env.clock.Now()
		switchSecurityGeneration(
			t, env, 1, closedAt,
			bffCompleteRecoveryEvidence(env.fixture.TenantKey, 1, closedAt),
		)
		before := env.fake.snapshot()

		oldAccess := env.bffRecoveryAccessCall(t, loginRsp0.AccessToken)
		oldAccess.requireTrustedBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "旧代次会话访问拒绝且无活动记账", env.fake.snapshot(), before)

		oldRefresh := env.bffRecoveryRefreshCall(t, loginRsp0.RefreshToken, "recovery-refresh-0001")
		oldRefresh.requireTrustedBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		env.bffRequireStateEqual(t, "旧代次会话刷新拒绝且不签发新 Token", env.fake.snapshot(), before)

		oldDeclarationBody := bffLoginBody(t, env.fixture, "login-result-recovery-old", closedAt.Unix())
		oldDeclaration := env.callSpec(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/login", purpose: "login",
			plaintext: oldDeclarationBody,
		})
		oldDeclaration.requireTrustedBusinessError(t, pb.ErrorCode_LOGIN_DECLARATION_REJECTED, http.StatusUnauthorized)
		env.bffRequireStateEqual(t, "切换前 OAuth 声明拒绝且不消费", env.fake.snapshot(), before)

		env.clock.Advance(5 * time.Second)
		newDeclarationBody := bffLoginBody(
			t, env.fixture, "login-result-recovery-new", env.clock.Now().Unix(),
		)
		newDeclaration := env.callSpec(t, bffCallSpec{
			method: http.MethodPost, path: "/bff/v1/login", purpose: "login",
			plaintext: newDeclarationBody,
		})
		var newLoginRsp pb.AdminLoginRsp
		newDeclaration.requireTrustedSuccess(t, &newLoginRsp)
		if newLoginRsp.SessionId == loginRsp0.SessionId || newLoginRsp.SessionId == "" {
			t.Fatalf("恢复后的新声明会话 = %q; want 与旧会话不同的新会话", newLoginRsp.SessionId)
		}
		newSession := env.bffFindSession(t, newLoginRsp.SessionId)
		if newSession.SecurityGeneration != 1 || newSession.AccountId == "" {
			t.Fatalf("新声明会话 = %+v; want 安全代次 1", newSession)
		}
		newAccess := env.bffRecoveryAccessCall(t, newLoginRsp.AccessToken)
		var profile pb.AdminProfileRsp
		newAccess.requireTrustedSuccess(t, &profile)
		if profile.AccountId != newSession.AccountId || profile.UnionId != env.fixture.UnionID {
			t.Fatalf("新代次会话本人资料 = %+v; want 新会话账号与 fixture union", &profile)
		}

		stillOldAccess := env.bffRecoveryAccessCall(t, loginRsp0.AccessToken)
		stillOldAccess.requireTrustedBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		stillOldRefresh := env.bffRecoveryRefreshCall(t, loginRsp0.RefreshToken, "recovery-refresh-0002")
		stillOldRefresh.requireTrustedBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		oldSession := env.bffFindSession(t, loginRsp0.SessionId)
		if oldSession.SecurityGeneration != 0 || oldSession.RevokedAt != 0 {
			t.Fatalf("旧会话 = (session_id=%q, security_generation=%d, revoked_at=%d); want (security_generation=0, revoked_at=0)",
				oldSession.SessionId, oldSession.SecurityGeneration, oldSession.RevokedAt)
		}
	})
}
