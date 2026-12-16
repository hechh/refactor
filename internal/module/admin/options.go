// Package admin 承载后台业务模块的私有配置解析与校验。
package admin

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const _MAX_REVIEW_BUDGET = 15 * time.Minute

// Options 是 admin 模块私有配置片段的归一化结果。
// 会话期限与撤权结果上限由已确认业务规则固定，不提供可改写上限的配置字段；
// 审计策略字段待 Q-13 确认，本入口不虚构该片段。
type Options struct {
	Feishu FeishuOptions // 飞书租户与 Gin 自身应用凭据引用
	Review ReviewOptions // 在职复核批次、超时与重试预算
}

// FeishuOptions 保存目标租户与 Gin 自身飞书应用的凭据引用，不包含 BFF 应用密钥。
type FeishuOptions struct {
	TenantKey            string // 目标企业租户标识，必须非空
	AppID                string // Gin 自身飞书应用标识，必须非空
	AppSecretRef         string // 应用密钥引用，必须为 env: 或 file: 引用
	VerificationTokenRef string // 回调验签令牌引用，必须为 env: 或 file: 引用
	EncryptKeyRef        string // 回调事件解密密钥引用，必须为 env: 或 file: 引用
}

// ReviewOptions 保存在职复核的批次、单次查询与重试预算；数值由调用方显式注入。
type ReviewOptions struct {
	BatchSize     int           // 单批处理的员工数上限，必须大于 0
	BatchTimeout  time.Duration // 单批总预算，必须大于 0 且不超过 Budget
	QueryTimeout  time.Duration // 单次通讯录查询超时，必须大于 0 且不超过 BatchTimeout
	RetryLimit    int           // 单次查询失败后的重试次数，不得小于 0
	RetryInterval time.Duration // 相邻重试间隔，不得小于 0
	Budget        time.Duration // 一次复核允许的总时长，必须大于 0 且不超过 15 分钟
}

// ParseOptions 将公共加载层传入的 admin 原始片段归一化并校验为 Options。
// 片段必须提供 feishu 与 review；未知配置项会被拒绝，模块不反向依赖公共配置包。
func ParseOptions(raw map[string]any) (Options, error) {
	if len(raw) == 0 {
		return Options{}, optionsError("admin 配置片段不能为空")
	}
	if err := rejectUnknown("admin", raw, "feishu", "review"); err != nil {
		return Options{}, err
	}
	feishuRaw, err := childMap("admin.feishu", raw, "feishu")
	if err != nil {
		return Options{}, err
	}
	reviewRaw, err := childMap("admin.review", raw, "review")
	if err != nil {
		return Options{}, err
	}

	var options Options
	if err := parseFeishu(feishuRaw, &options.Feishu); err != nil {
		return Options{}, err
	}
	if err := parseReview(reviewRaw, &options.Review); err != nil {
		return Options{}, err
	}
	normalizeOptions(&options)
	if err := options.Validate(); err != nil {
		return Options{}, err
	}
	return options, nil
}

// Validate 校验已归一化的 Options；它不补默认值，直接构造的选项也必须满足同一约束。
func (o *Options) Validate() error {
	if o == nil {
		return optionsError("配置选项为空")
	}
	if err := o.Feishu.validate(); err != nil {
		return err
	}
	return o.Review.validate()
}

func (o *FeishuOptions) validate() error {
	if err := requireText("admin.feishu.tenant_key", o.TenantKey); err != nil {
		return err
	}
	if err := requireText("admin.feishu.app_id", o.AppID); err != nil {
		return err
	}
	refs := []struct {
		path  string
		value string
	}{
		{"admin.feishu.app_secret_ref", o.AppSecretRef},
		{"admin.feishu.verification_token_ref", o.VerificationTokenRef},
		{"admin.feishu.encrypt_key_ref", o.EncryptKeyRef},
	}
	for _, item := range refs {
		if err := validateRef(item.path, item.value); err != nil {
			return err
		}
	}
	return nil
}

func (o *ReviewOptions) validate() error {
	if o.BatchSize <= 0 {
		return optionsError("admin.review.batch_size 必须大于 0")
	}
	if o.BatchTimeout <= 0 {
		return optionsError("admin.review.batch_timeout 必须大于 0")
	}
	if o.QueryTimeout <= 0 {
		return optionsError("admin.review.query_timeout 必须大于 0")
	}
	if o.RetryLimit < 0 {
		return optionsError("admin.review.retry_limit 不能为负数")
	}
	if o.RetryInterval < 0 {
		return optionsError("admin.review.retry_interval 不能为负数")
	}
	if o.Budget <= 0 {
		return optionsError("admin.review.budget 必须大于 0")
	}
	if o.Budget > _MAX_REVIEW_BUDGET {
		return optionsError("admin.review.budget 不得超过 15 分钟上限")
	}
	if o.BatchTimeout > o.Budget {
		return optionsError("admin.review.batch_timeout 不得超过 admin.review.budget")
	}
	if o.QueryTimeout > o.BatchTimeout {
		return optionsError("admin.review.query_timeout 不得超过 admin.review.batch_timeout")
	}
	return o.validateRetryBudget()
}

// validateRetryBudget 以除法比较最坏重试耗时，避免极大重试次数导致时长乘法溢出。
func (o *ReviewOptions) validateRetryBudget() error {
	maxAttempts := int64(o.BatchTimeout / o.QueryTimeout)
	if int64(o.RetryLimit) >= maxAttempts {
		return optionsError("admin.review.retry_limit 的重试最坏耗时超过 admin.review.batch_timeout")
	}
	queryBudget := time.Duration(int64(o.RetryLimit)+1) * o.QueryTimeout
	remaining := o.BatchTimeout - queryBudget
	if o.RetryInterval > 0 && int64(o.RetryLimit) > int64(remaining/o.RetryInterval) {
		return optionsError("admin.review.retry_interval 的重试最坏耗时超过 admin.review.batch_timeout")
	}
	return nil
}

// rejectUnknown 按固定顺序拒绝未知键，避免配置拼写被静默忽略。
func rejectUnknown(path string, raw map[string]any, allowed ...string) error {
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		isAllowed := false
		for _, candidate := range allowed {
			if key == candidate {
				isAllowed = true
				break
			}
		}
		if !isAllowed {
			return optionsError("%s.%s 是未知配置项", path, key)
		}
	}
	return nil
}

func childMap(path string, raw map[string]any, key string) (map[string]any, error) {
	value, ok := raw[key]
	if !ok || value == nil {
		return nil, optionsError("%s 缺失", path)
	}
	section, ok := value.(map[string]any)
	if !ok {
		return nil, optionsError("%s 必须为映射", path)
	}
	return section, nil
}

func parseFeishu(raw map[string]any, out *FeishuOptions) error {
	if err := rejectUnknown(
		"admin.feishu",
		raw,
		"tenant_key",
		"app_id",
		"app_secret_ref",
		"verification_token_ref",
		"encrypt_key_ref",
	); err != nil {
		return err
	}
	fields := []struct {
		key    string
		target *string
	}{
		{"tenant_key", &out.TenantKey},
		{"app_id", &out.AppID},
		{"app_secret_ref", &out.AppSecretRef},
		{"verification_token_ref", &out.VerificationTokenRef},
		{"encrypt_key_ref", &out.EncryptKeyRef},
	}
	for _, field := range fields {
		value, err := stringField("admin.feishu."+field.key, raw, field.key)
		if err != nil {
			return err
		}
		*field.target = value
	}
	return nil
}

func parseReview(raw map[string]any, out *ReviewOptions) error {
	if err := rejectUnknown(
		"admin.review",
		raw,
		"batch_size",
		"batch_timeout",
		"query_timeout",
		"retry_limit",
		"retry_interval",
		"budget",
	); err != nil {
		return err
	}
	var err error
	if out.BatchSize, err = intField("admin.review.batch_size", raw, "batch_size"); err != nil {
		return err
	}
	if out.BatchTimeout, err = durationField("admin.review.batch_timeout", raw, "batch_timeout"); err != nil {
		return err
	}
	if out.QueryTimeout, err = durationField("admin.review.query_timeout", raw, "query_timeout"); err != nil {
		return err
	}
	if out.RetryLimit, err = intField("admin.review.retry_limit", raw, "retry_limit"); err != nil {
		return err
	}
	if out.RetryInterval, err = durationField("admin.review.retry_interval", raw, "retry_interval"); err != nil {
		return err
	}
	out.Budget, err = durationField("admin.review.budget", raw, "budget")
	return err
}

func stringField(path string, raw map[string]any, key string) (string, error) {
	value, ok := raw[key]
	if !ok || value == nil {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", optionsError("%s 必须为字符串", path)
	}
	return text, nil
}

func intField(path string, raw map[string]any, key string) (int, error) {
	value, ok := raw[key]
	if !ok || value == nil {
		return 0, nil
	}
	switch typed := value.(type) {
	case int:
		return typed, nil
	case int64:
		if int64(int(typed)) != typed {
			return 0, optionsError("%s 必须为整数", path)
		}
		return int(typed), nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, optionsError("%s 必须为整数", path)
		}
		return parsed, nil
	default:
		return 0, optionsError("%s 必须为整数", path)
	}
}

func durationField(path string, raw map[string]any, key string) (time.Duration, error) {
	value, ok := raw[key]
	if !ok || value == nil {
		return 0, nil
	}
	switch typed := value.(type) {
	case time.Duration:
		return typed, nil
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return 0, nil
		}
		parsed, err := time.ParseDuration(text)
		if err != nil {
			return 0, optionsError("%s 必须为合法时长", path)
		}
		return parsed, nil
	default:
		return 0, optionsError("%s 必须为合法时长", path)
	}
}

func normalizeOptions(options *Options) {
	options.Feishu.TenantKey = strings.TrimSpace(options.Feishu.TenantKey)
	options.Feishu.AppID = strings.TrimSpace(options.Feishu.AppID)
	options.Feishu.AppSecretRef = strings.TrimSpace(options.Feishu.AppSecretRef)
	options.Feishu.VerificationTokenRef = strings.TrimSpace(options.Feishu.VerificationTokenRef)
	options.Feishu.EncryptKeyRef = strings.TrimSpace(options.Feishu.EncryptKeyRef)
}

func requireText(path, value string) error {
	if strings.TrimSpace(value) != value {
		return optionsError("%s 未归一化，含首尾空白", path)
	}
	if value == "" {
		return optionsError("%s 不能为空", path)
	}
	if strings.ContainsAny(value, "\r\n\t") {
		return optionsError("%s 不能包含控制字符", path)
	}
	return nil
}

func validateRef(path, value string) error {
	if value == "" {
		return optionsError("%s 不能为空", path)
	}
	if strings.TrimSpace(value) != value {
		return optionsError("%s 未归一化，含首尾空白", path)
	}
	if strings.ContainsAny(value, "\r\n\t") {
		return optionsError("%s 不能包含控制字符", path)
	}
	if name, ok := strings.CutPrefix(value, "env:"); ok {
		if !isEnvName(name) {
			return optionsError("%s 的 env 引用名不合法", path)
		}
		return nil
	}
	if file, ok := strings.CutPrefix(value, "file:"); ok {
		if strings.TrimSpace(file) == "" {
			return optionsError("%s 的 file 引用路径不能为空", path)
		}
		return nil
	}
	return optionsError("%s 必须使用 env: 或 file: 引用，禁止写入明文", path)
}

func isEnvName(name string) bool {
	if name == "" {
		return false
	}
	for index, char := range name {
		if char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') {
			continue
		}
		if index > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}

func optionsError(format string, args ...any) error {
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "校验 admin 配置失败: "+format, args...)
}
