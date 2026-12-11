package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platform-admin/framework/secure"
	"platform-admin/protobuf/pb"
)

func TestMemoryStore_LiveSession_Terminal(t *testing.T) {
	for _, missingUser := range []bool{false, true} {
		name, want := "[BR-05/AC-16] 到期不可恢复", secure.ErrSessionExpired
		if missingUser {
			name, want = "[BR-05/AC-19] 用户缺失终止会话", secure.ErrSessionInvalid
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Unix(1700000000, 0)
			start := now
			ms := uint64(now.UnixMilli())
			store := NewMemoryStore(StoreConfig{Now: func() time.Time { return now }})
			user := &pb.UserModel{
				UserId: "owner", Username: "Owner", Status: pb.UserStatus_USER_STATUS_ACTIVE,
			}
			hash := sha256.Sum256([]byte("session fixture"))
			store.users["owner"] = user
			store.sessions["target"] = &pb.SessionModel{
				SessionId: "target", UserId: "owner", CookieSecretHash: hash[:],
				IdleExpiresAt: ms + 1000, AbsoluteExpiresAt: ms + 2000,
			}
			other := &pb.SessionModel{SessionId: "other"}
			store.sessions["other"] = other
			if missingUser {
				delete(store.users, "owner")
			} else {
				now = start.Add(time.Second)
			}
			if _, err := store.Resolve(ctx, "target", hash); !errors.Is(err, want) {
				t.Fatalf("首次拒绝 = %v，期望 %v", err, want)
			}
			store.users["owner"] = user
			now = start
			if _, err := store.Resolve(ctx, "target", hash); err == nil {
				t.Fatal("已终止的会话重新生效")
			}
			if store.sessions["other"] != other || other.EndedAt != nil {
				t.Fatal("拒绝请求不应终止其他会话")
			}
		})
	}
}

func TestMemoryStore(t *testing.T) {
	t.Run("[BR-14/AC-19] 原子准入与刷新重放", func(t *testing.T) {
		ctx := context.Background()
		now := time.Unix(1700000000, 0).UTC()
		ms := uint64(now.UnixMilli())
		store := NewMemoryStore(StoreConfig{Now: func() time.Time { return now }, IdleTTL: 30 * time.Minute, WindowPast: 5 * time.Minute, WindowFuture: 30 * time.Second, NonceTTL: 6 * time.Minute})
		user := &pb.UserModel{UserId: "user", Username: "Example", Status: pb.UserStatus_USER_STATUS_ACTIVE}
		if err := store.CreateUser(ctx, user); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateUser(ctx, &pb.UserModel{UserId: "not-same", Username: "Example"}); !errors.Is(err, ErrUsernameTaken) {
			t.Fatalf("duplicate = %v", err)
		}
		sessionHash := sha256.Sum256([]byte("session fixture"))
		oldHash := sha256.Sum256([]byte("old token fixture"))
		nextHash := sha256.Sum256([]byte("next token fixture"))
		session := &pb.SessionModel{SessionId: "session", UserId: "user", CookieSecretHash: sessionHash[:], HmacKey: make([]byte, 32), CreatedAt: ms, LastActivityAt: ms, IdleExpiresAt: ms + 1800000, AbsoluteExpiresAt: ms + 28800000}
		old := &pb.RefreshTokenModel{SessionId: "session", UserId: "user", TokenHash: oldHash[:], IssuedAt: ms, ExpiresAt: ms + 28800000, Generation: 1}
		if err := store.CreateSession(ctx, session, old); err != nil {
			t.Fatal(err)
		}
		credential := secure.Credential{ID: "session", Digest: sessionHash}
		admission := secure.Admission{Claims: secure.Claims{Subject: "user", SessionID: "session", ValidUntil: now.Add(time.Minute)}, Credential: credential,
			Proof: secure.Proof{Nonce: "0123456789abcdef0123456789abcdef", TimestampMillis: now.Add(-5 * time.Minute).UnixMilli()}}
		var winners atomic.Int32
		var workers sync.WaitGroup
		for range 8 {
			workers.Go(func() {
				switch err := store.Admit(ctx, admission); {
				case err == nil:
					winners.Add(1)
				case !errors.Is(err, secure.ErrReplay):
					t.Errorf("admit: %v", err)
				}
			})
		}
		workers.Wait()
		if winners.Load() != 1 {
			t.Fatalf("admitted %d times", winners.Load())
		}
		if _, err := store.RotateRefresh(ctx, "user", "session", oldHash, nextHash, 8*time.Hour); err != nil {
			t.Fatal(err)
		}
		if _, err := store.RotateRefresh(ctx, "user", "session", oldHash, nextHash, 8*time.Hour); !errors.Is(err, ErrRefreshReused) {
			t.Fatalf("replay = %v", err)
		}
		if _, err := store.Resolve(ctx, "session", sessionHash); !errors.Is(err, secure.ErrSessionInvalid) {
			t.Fatalf("ended session resolve = %v", err)
		}
	})
}
