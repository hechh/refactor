package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"time"

	"github.com/google/uuid"
	"platform-admin/framework/secure"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// createSession 在提交会话前准备所有随机材料和 access token。
func (s *Service) createSession(ctx context.Context, subject string) (Credentials, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return Credentials{}, uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	secret, digest, err := randomSecret()
	if err != nil {
		return Credentials{}, err
	}
	refresh, refreshHash, err := randomSecret()
	if err != nil {
		return Credentials{}, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return Credentials{}, uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	access, expiration, err := s.tokens.Issue(subject, id.String())
	if err != nil {
		return Credentials{}, uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	now := s.cfg.Now().UTC().Truncate(time.Millisecond)
	absolute := now.Add(s.cfg.AbsoluteTTL)
	session := &pb.SessionModel{SessionId: id.String(), UserId: subject, CookieSecretHash: digest[:], HmacKey: key,
		CreatedAt: uint64(now.UnixMilli()), LastActivityAt: uint64(now.UnixMilli()),
		IdleExpiresAt: uint64(now.Add(s.cfg.IdleTTL).UnixMilli()), AbsoluteExpiresAt: uint64(absolute.UnixMilli())}
	first := &pb.RefreshTokenModel{SessionId: id.String(), UserId: subject, TokenHash: refreshHash[:],
		IssuedAt: uint64(now.UnixMilli()), ExpiresAt: uint64(now.Add(s.cfg.RefreshTTL).UnixMilli()), Generation: 1}
	if err := s.store.CreateSession(ctx, session, first); err != nil {
		return Credentials{}, err
	}
	return Credentials{AccessToken: access, SigningKey: encodeSecret(key), SessionCookie: id.String() + "." + secret,
		RefreshCookie: refresh, ExpiresIn: remaining(expiration, now), AbsoluteExpiresAt: absolute}, nil
}

func randomSecret() (string, [32]byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	return encodeSecret(raw[:]), sha256.Sum256(raw[:]), nil
}

func providedHash(value string) ([32]byte, bool) {
	raw, ok := secure.DecodeSecret(value)
	if !ok {
		return [32]byte{}, false
	}
	return sha256.Sum256(raw), true
}

func encodeSecret(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func remaining(expiration, now time.Time) int64 {
	return max(0, int64(expiration.Sub(now)/time.Second))
}
