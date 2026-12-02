package domain

import (
	"errors"
	"time"
)

var (
	// ErrInvalidTokenID 表示令牌标识为空。
	ErrInvalidTokenID = errors.New("令牌标识不能为空")
	// ErrInvalidTTL 表示令牌有效期不大于零。
	ErrInvalidTTL = errors.New("令牌有效期必须大于零")
	// ErrDuplicateToken 表示令牌标识已经存在。
	ErrDuplicateToken = errors.New("令牌标识已存在")
	// ErrTokenNotFound 表示要校验的令牌不存在。
	ErrTokenNotFound = errors.New("令牌不存在")
	// ErrTokenExpired 表示令牌已经到达或超过到期时刻。
	ErrTokenExpired = errors.New("令牌已过期")
	// ErrTokenAlreadyUsed 表示令牌已经使用，不能重复校验。
	ErrTokenAlreadyUsed = errors.New("令牌已使用")
)

// record 是聚合内部的令牌记录。
type record struct {
	expiresAt time.Time
	used      bool
}

// Store 是一次性令牌聚合根，守护标识唯一、有效期与单次使用的不变量。
// 必须通过 NewStore 创建；零值不能使用。
type Store struct {
	tokens map[string]record
}

// NewStore 创建空的令牌存储。
func NewStore() *Store {
	return &Store{tokens: map[string]record{}}
}

// Issue 签发令牌：按顺序拒绝空标识、非正有效期与重复标识。
func (store *Store) Issue(id string, ttl time.Duration, now time.Time) error {
	if id == "" {
		return ErrInvalidTokenID
	}
	if ttl <= 0 {
		return ErrInvalidTTL
	}
	if _, exists := store.tokens[id]; exists {
		return ErrDuplicateToken
	}

	store.tokens[id] = record{expiresAt: now.Add(ttl)}
	return nil
}

// Verify 校验令牌：按顺序拒绝不存在、已过期与已使用的令牌；成功时标记为已使用。
func (store *Store) Verify(id string, now time.Time) error {
	current, exists := store.tokens[id]
	if !exists {
		return ErrTokenNotFound
	}
	if !now.Before(current.expiresAt) {
		return ErrTokenExpired
	}
	if current.used {
		return ErrTokenAlreadyUsed
	}

	current.used = true
	store.tokens[id] = current
	return nil
}
