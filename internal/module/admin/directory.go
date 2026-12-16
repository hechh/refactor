package admin

// 本文件实现 admin 模块使用 Gin 自身飞书应用查询通讯录的适配器。
// 只接受可信租户与员工 union_id，按 design §2.5 归一化任职、超管和资料证据；
// 字段缺失、供应商错误和超时均不推断离职，任职归属一律保持未知。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// 以下上限用于外部响应的有界读取与令牌缓存的防御性边界；60 秒提前量来自 design §2.5。
const (
	_FEISHU_DEFAULT_BASE_URL    = "https://open.feishu.cn"
	_FEISHU_TOKEN_PATH          = "/open-apis/auth/v3/tenant_access_token/internal"
	_FEISHU_USER_PATH           = "/open-apis/contact/v3/users/"
	_FEISHU_TOKEN_SAFETY_MARGIN = 60 * time.Second
	_FEISHU_MAX_RESPONSE_BYTES  = 1 << 20
	_FEISHU_MAX_ID_LENGTH       = 128
	_FEISHU_MAX_TOKEN_EXPIRE    = int64(7 * 24 * 60 * 60)
)

// errFeishuBodyTooLarge 表示飞书响应或回调请求体超过有界读取上限。
var errFeishuBodyTooLarge = errors.New("飞书请求或响应超出有界读取上限")

// FeishuSecrets 是已解析的 Gin 自身飞书应用与独立回调密钥，只保存在内存中。
type FeishuSecrets struct {
	AppSecret         string // Gin 自身飞书应用的 app_secret
	VerificationToken string // 回调来源校验使用的 Verification Token
	EncryptKey        string // 事件回调载荷的 Encrypt Key
}

// LoadFeishuSecrets 按 FeishuOptions 中的 env:/file: 引用读取密钥，拒绝缺失或明文引用。
func LoadFeishuSecrets(ctx context.Context, options FeishuOptions) (FeishuSecrets, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return FeishuSecrets{}, optionsError("解析飞书密钥已取消: %w", err)
	}
	if err := options.validate(); err != nil {
		return FeishuSecrets{}, err
	}
	appSecret, err := loadFeishuSecret(ctx, "admin.feishu.app_secret_ref", options.AppSecretRef)
	if err != nil {
		return FeishuSecrets{}, err
	}
	verificationToken, err := loadFeishuSecret(
		ctx,
		"admin.feishu.verification_token_ref", options.VerificationTokenRef,
	)
	if err != nil {
		return FeishuSecrets{}, err
	}
	encryptKey, err := loadFeishuSecret(ctx, "admin.feishu.encrypt_key_ref", options.EncryptKeyRef)
	if err != nil {
		return FeishuSecrets{}, err
	}
	return FeishuSecrets{
		AppSecret:         appSecret,
		VerificationToken: verificationToken,
		EncryptKey:        encryptKey,
	}, nil
}

// loadFeishuSecret 按引用读取单个密钥；错误消息只包含配置字段，不包含密钥值。
func loadFeishuSecret(ctx context.Context, field, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", optionsError("%s 读取被取消: %w", field, err)
	}
	if name, ok := strings.CutPrefix(ref, "env:"); ok {
		value, exists := os.LookupEnv(name)
		if !exists || strings.TrimSpace(value) == "" {
			return "", optionsError("%s 引用的环境变量缺失或为空", field)
		}
		return value, nil
	}
	if file, ok := strings.CutPrefix(ref, "file:"); ok {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", optionsError("%s 读取密钥文件失败: %v", field, err)
		}
		value := strings.TrimSpace(string(raw))
		if value == "" {
			return "", optionsError("%s 引用的密钥文件为空", field)
		}
		return value, nil
	}
	return "", optionsError("%s 必须使用 env: 或 file: 引用", field)
}

// DirectoryClientOptions 是创建 DirectoryClient 的显式配置与注入点。
type DirectoryClientOptions struct {
	Feishu     FeishuOptions    // 归一化后的飞书租户与应用配置
	Secrets    FeishuSecrets    // 已解析的飞书应用密钥
	HTTPClient *http.Client     // 可选 HTTP 客户端；为空时使用禁止重定向、期限由 ctx 控制的客户端
	Now        func() time.Time // 可选受控时钟；为空时使用 time.Now
	BaseURL    string           // 可选飞书开放平台地址；为空时使用生产地址
}

// DirectoryClient 使用 Gin 自身应用身份查询飞书通讯录 v3 单用户并归一化证据。
type DirectoryClient struct {
	tenantKey       string              // 目标租户；只查询该租户通讯录
	appID           string              // Gin 自身飞书应用 ID
	appSecret       string              // Gin 自身飞书应用密钥；只保存在内存
	baseURL         string              // 飞书开放平台基址
	client          *http.Client        // 发起有界 HTTP 请求的客户端
	now             func() time.Time    // 受控时钟
	mu              sync.Mutex          // 保护 token、validUntil 与 inflight 的并发读写
	token           string              // 缓存的应用访问令牌；不落盘
	validUntil      time.Time           // 缓存令牌的可复用截止时间（到期前 60 秒）
	inflight        *feishuTokenAttempt // 当前进行中的令牌获取；等待者共享同一次结果
	beforeTokenWait func()              // 测试可观察的等待入口；生产保持 nil
}

var _ IDirectory = (*DirectoryClient)(nil)

// feishuTokenAttempt 是一次进行中的令牌获取，done 关闭前结果字段不可读取。
type feishuTokenAttempt struct {
	done  chan struct{} // 获取完成后关闭，向所有等待者发布结果
	token string        // 获取成功时的应用访问令牌
	err   error         // 获取失败时的错误
}

// NewDirectoryClient 校验显式配置后创建通讯录适配器；缺少必要依赖时拒绝构造。
func NewDirectoryClient(options DirectoryClientOptions) (*DirectoryClient, error) {
	if !validFeishuConfigText(options.Feishu.TenantKey) {
		return nil, directoryConfigError("admin.feishu.tenant_key 未归一化或为空")
	}
	if !validFeishuConfigText(options.Feishu.AppID) {
		return nil, directoryConfigError("admin.feishu.app_id 未归一化或为空")
	}
	if strings.TrimSpace(options.Secrets.AppSecret) == "" {
		return nil, directoryConfigError("飞书应用密钥未配置")
	}
	baseURL := options.BaseURL
	if baseURL == "" {
		baseURL = _FEISHU_DEFAULT_BASE_URL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, directoryConfigError("飞书开放平台地址不是受支持的 HTTP(S) 基址")
	}
	httpClient := options.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &DirectoryClient{
		tenantKey: options.Feishu.TenantKey,
		appID:     options.Feishu.AppID,
		appSecret: options.Secrets.AppSecret,
		baseURL:   baseURL,
		client:    httpClient,
		now:       now,
	}, nil
}

// LookupEmployee 按目标租户与 union_id 查询单用户并返回归一化证据。
// 调用级失败返回错误；员工级字段缺失只保留对应维度零值，不能映射为离职或普通权限。
func (c *DirectoryClient) LookupEmployee(
	ctx context.Context,
	tenantKey string,
	unionID string,
) (DirectoryEvidence, error) {
	if c == nil {
		return DirectoryEvidence{}, uerror.New(pb.ErrorCode_INTERNAL, "查询飞书通讯录失败: 客户端未初始化")
	}
	ctx = nonNilContext(ctx)
	if err := c.validateLookupTarget(tenantKey, unionID); err != nil {
		return DirectoryEvidence{}, err
	}
	if err := ctx.Err(); err != nil {
		return DirectoryEvidence{}, directoryLookupError("查询飞书通讯录已取消: %w", err)
	}
	token, err := c.tenantAccessToken(ctx)
	if err != nil {
		return DirectoryEvidence{}, err
	}
	user, err := c.fetchFeishuUser(ctx, token, unionID)
	if err != nil {
		return DirectoryEvidence{}, err
	}
	evidence, err := normalizeFeishuDirectoryUser(c.tenantKey, unionID, user)
	if err != nil {
		return DirectoryEvidence{}, err
	}
	return evidence, nil
}

// validateLookupTarget 只接受配置租户与有界、归一化的 union_id，拒绝作为身份来源的 open_id。
func (c *DirectoryClient) validateLookupTarget(tenantKey, unionID string) error {
	if !validFeishuConfigText(tenantKey) {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "查询飞书通讯录失败: 可信租户标识不合法")
	}
	if tenantKey != c.tenantKey {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "查询飞书通讯录失败: 租户与 Gin 飞书应用配置不一致")
	}
	if !validFeishuConfigText(unionID) || !utf8.ValidString(unionID) ||
		utf8.RuneCountInString(unionID) > _FEISHU_MAX_ID_LENGTH {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "查询飞书通讯录失败: 员工 union_id 不合法")
	}
	return nil
}

// tenantAccessToken 在内存缓存应用令牌到到期前 60 秒。
// 同一时刻只允许一个获取在途，锁内不执行 HTTP I/O；等待者可在自己的 ctx 取消时及时返回。
func (c *DirectoryClient) tenantAccessToken(ctx context.Context) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", directoryLookupError("获取飞书应用令牌已取消: %w", err)
		}
		c.mu.Lock()
		if c.token != "" && c.now().Before(c.validUntil) {
			token := c.token
			c.mu.Unlock()
			return token, nil
		}
		if pending := c.inflight; pending != nil {
			hook := c.beforeTokenWait
			c.mu.Unlock()
			if hook != nil {
				hook()
			}
			select {
			case <-pending.done:
				if err := ctx.Err(); err != nil {
					return "", directoryLookupError("等待飞书应用令牌已取消: %w", err)
				}
				if pending.err != nil {
					return "", pending.err
				}
				return pending.token, nil
			case <-ctx.Done():
				return "", directoryLookupError("等待飞书应用令牌已取消: %w", ctx.Err())
			}
		}
		pending := &feishuTokenAttempt{done: make(chan struct{})}
		c.inflight = pending
		c.mu.Unlock()

		token, validUntil, err := c.fetchTenantAccessToken(ctx)

		c.mu.Lock()
		pending.token = token
		pending.err = err
		if err == nil {
			c.token = token
			c.validUntil = validUntil
		}
		if c.inflight == pending {
			c.inflight = nil
		}
		close(pending.done)
		c.mu.Unlock()
		if err != nil {
			return "", err
		}
		return token, nil
	}
}

// fetchTenantAccessToken 以 Gin 自身应用凭据换取 tenant_access_token。
func (c *DirectoryClient) fetchTenantAccessToken(ctx context.Context) (string, time.Time, error) {
	payload, err := json.Marshal(map[string]string{
		"app_id":     c.appID,
		"app_secret": c.appSecret,
	})
	if err != nil {
		return "", time.Time{}, directoryLookupError("编码飞书应用令牌请求失败: %w", err)
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.baseURL+_FEISHU_TOKEN_PATH, bytes.NewReader(payload),
	)
	if err != nil {
		return "", time.Time{}, directoryLookupError("创建飞书应用令牌请求失败: %w", err)
	}
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	request.Header.Set("Accept", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return "", time.Time{}, directoryLookupError("获取飞书应用令牌失败: %w", err)
	}
	defer func() {
		// 响应体由本函数读取或放弃，关闭失败不覆盖主结果。
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return "", time.Time{}, directoryLookupError(
			"获取飞书应用令牌失败: HTTP 状态码 %d", response.StatusCode,
		)
	}
	body, err := readBoundedBody(response.Body, _FEISHU_MAX_RESPONSE_BYTES)
	if err != nil {
		return "", time.Time{}, directoryLookupError("读取飞书应用令牌响应失败: %w", err)
	}
	var parsed feishuTenantTokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", time.Time{}, directoryLookupError("解析飞书应用令牌响应失败: %w", err)
	}
	if parsed.Code != 0 {
		return "", time.Time{}, directoryLookupError(
			"获取飞书应用令牌失败: 供应商错误码 %d", parsed.Code,
		)
	}
	if strings.TrimSpace(parsed.TenantAccessToken) == "" {
		return "", time.Time{}, directoryLookupError("获取飞书应用令牌失败: 响应缺少 tenant_access_token")
	}
	if parsed.Expire <= 0 || parsed.Expire > _FEISHU_MAX_TOKEN_EXPIRE {
		return "", time.Time{}, directoryLookupError("获取飞书应用令牌失败: 响应 expire 不合法")
	}
	validUntil := c.now().Add(
		time.Duration(parsed.Expire)*time.Second - _FEISHU_TOKEN_SAFETY_MARGIN,
	)
	return parsed.TenantAccessToken, validUntil, nil
}

// fetchFeishuUser 调用通讯录 v3 单用户接口；401/403 只清除缓存令牌，绝不映射成离职。
func (c *DirectoryClient) fetchFeishuUser(
	ctx context.Context,
	token string,
	unionID string,
) (*feishuUser, error) {
	rawURL := c.baseURL + _FEISHU_USER_PATH + url.PathEscape(unionID) +
		"?user_id_type=union_id&department_id_type=open_department_id"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, directoryLookupError("创建飞书通讯录查询失败: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return nil, directoryLookupError("查询飞书通讯录失败: %w", err)
	}
	defer func() {
		// 响应体由本函数读取或放弃，关闭失败不覆盖主结果。
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			c.invalidateToken(token)
		}
		return nil, directoryLookupError("查询飞书通讯录失败: HTTP 状态码 %d", response.StatusCode)
	}
	body, err := readBoundedBody(response.Body, _FEISHU_MAX_RESPONSE_BYTES)
	if err != nil {
		return nil, directoryLookupError("读取飞书通讯录响应失败: %w", err)
	}
	var parsed feishuUserResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, directoryLookupError("解析飞书通讯录响应失败: %w", err)
	}
	if parsed.Code != 0 {
		return nil, directoryLookupError("查询飞书通讯录失败: 供应商错误码 %d", parsed.Code)
	}
	if parsed.Data.User == nil {
		return nil, directoryLookupError("查询飞书通讯录失败: 响应缺少用户信息")
	}
	return parsed.Data.User, nil
}

// invalidateToken 仅在缓存仍是本次失败令牌时清除，避免覆盖并发获取的新令牌。
func (c *DirectoryClient) invalidateToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token = ""
		c.validUntil = time.Time{}
	}
}

// normalizeFeishuDirectoryUser 校验响应主体并生成与查询租户、union_id 绑定的独立证据。
func normalizeFeishuDirectoryUser(
	tenantKey string,
	requestedUnionID string,
	user *feishuUser,
) (DirectoryEvidence, error) {
	if user == nil {
		return DirectoryEvidence{}, directoryLookupError("查询飞书通讯录失败: 响应缺少用户信息")
	}
	if strings.TrimSpace(user.UnionID) == "" || user.UnionID != requestedUnionID {
		return DirectoryEvidence{}, directoryLookupError(
			"查询飞书通讯录失败: 响应 union_id 与查询主体不一致",
		)
	}
	return DirectoryEvidence{
		TenantKey:  tenantKey,
		UnionID:    requestedUnionID,
		Employment: normalizeFeishuEmployment(user.Status),
		SuperAdmin: normalizeFeishuSuperAdmin(user.IsTenantManager),
		Profile:    normalizeFeishuProfile(user),
	}, nil
}

// normalizeFeishuEmployment 按 design §2.5 映射任职：明确离职优先于暂停，缺失或冲突不可核验。
// is_unjoin 或未激活不映射在职，也不推断离职；归属一律 TenureAttributionUnknown。
func normalizeFeishuEmployment(status *feishuUserStatus) EmploymentEvidence {
	evidence := EmploymentEvidence{
		Outcome:     EmploymentUnknown,
		Attribution: TenureAttributionUnknown,
	}
	if status == nil {
		return evidence
	}
	if status.IsResigned != nil && *status.IsResigned ||
		status.IsExited != nil && *status.IsExited {
		evidence.Outcome = EmploymentDeparted
		return evidence
	}
	if status.IsFrozen != nil && *status.IsFrozen {
		evidence.Outcome = EmploymentSuspended
		return evidence
	}
	if status.IsActivated == nil || status.IsResigned == nil || status.IsExited == nil ||
		status.IsFrozen == nil || status.IsUnjoin == nil {
		return evidence
	}
	if *status.IsActivated && !*status.IsResigned && !*status.IsExited &&
		!*status.IsFrozen && !*status.IsUnjoin {
		evidence.Outcome = EmploymentActive
	}
	return evidence
}

// normalizeFeishuSuperAdmin 把 is_tenant_manager 三态独立归一化为超管证据。
func normalizeFeishuSuperAdmin(value *bool) SuperAdminEvidence {
	if value == nil {
		return SuperAdminEvidence{}
	}
	if *value {
		return SuperAdminEvidence{Outcome: SuperAdminEligible}
	}
	return SuperAdminEvidence{Outcome: SuperAdminIneligible}
}

// normalizeFeishuProfile 只映射实际存在的资料字段；缺失字段保持 nil，不清空已有资料。
func normalizeFeishuProfile(user *feishuUser) ProfileEvidence {
	var profile ProfileEvidence
	if strings.TrimSpace(user.Name) != "" {
		value := user.Name
		profile.Name = &value
	}
	if avatar := feishuAvatarURL(user.Avatar); avatar != "" {
		value := avatar
		profile.AvatarURL = &value
	}
	for _, departmentID := range user.DepartmentIDs {
		if strings.TrimSpace(departmentID) == "" {
			continue
		}
		value := departmentID
		profile.Department = &value
		break
	}
	if strings.TrimSpace(user.JobTitle) != "" {
		value := user.JobTitle
		profile.JobTitle = &value
	}
	return profile
}

// feishuAvatarURL 按原始、640、240、72 的顺序选择首个非空头像地址。
func feishuAvatarURL(avatar feishuAvatar) string {
	for _, value := range []string{
		avatar.AvatarOrigin, avatar.Avatar640, avatar.Avatar240, avatar.Avatar72,
	} {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// readBoundedBody 以 limit 为上限读取外部响应或请求体，超限时返回明确哨兵错误。
func readBoundedBody(reader io.Reader, limit int64) ([]byte, error) {
	if reader == nil {
		return nil, errors.New("读取飞书内容失败: 响应体缺失")
	}
	if limit <= 0 {
		limit = _FEISHU_MAX_RESPONSE_BYTES
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errFeishuBodyTooLarge
	}
	return body, nil
}

// validFeishuConfigText 判断配置文本非空、已归一化且不含控制字符。
func validFeishuConfigText(value string) bool {
	return value != "" && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "\x00\r\n\t")
}

func directoryConfigError(detail string) error {
	return uerror.New(pb.ErrorCode_INTERNAL, "创建飞书通讯录客户端失败: "+detail)
}

func directoryLookupError(format string, args ...any) error {
	return uerror.Errorf(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, format, args...)
}

// feishuTenantTokenResponse 是租户应用令牌端点的响应子集。
type feishuTenantTokenResponse struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int64  `json:"expire"`
}

// feishuUserResponse 是通讯录 v3 单用户响应的响应子集。
type feishuUserResponse struct {
	Code int            `json:"code"`
	Msg  string         `json:"msg"`
	Data feishuUserData `json:"data"`
}

type feishuUserData struct {
	User *feishuUser `json:"user"`
}

// feishuUser 是归一化所需的 data.user 字段；未列出的供应商字段不参与业务判断。
type feishuUser struct {
	UnionID         string            `json:"union_id"`
	Name            string            `json:"name"`
	Avatar          feishuAvatar      `json:"avatar"`
	DepartmentIDs   []string          `json:"department_ids"`
	JobTitle        string            `json:"job_title"`
	Status          *feishuUserStatus `json:"status"`
	IsTenantManager *bool             `json:"is_tenant_manager"`
}

type feishuAvatar struct {
	Avatar72     string `json:"avatar_72"`
	Avatar240    string `json:"avatar_240"`
	Avatar640    string `json:"avatar_640"`
	AvatarOrigin string `json:"avatar_origin"`
}

// feishuUserStatus 用指针区分字段缺失与明确 false，缺失不得当作否定证据。
type feishuUserStatus struct {
	IsActivated *bool `json:"is_activated"`
	IsFrozen    *bool `json:"is_frozen"`
	IsResigned  *bool `json:"is_resigned"`
	IsExited    *bool `json:"is_exited"`
	IsUnjoin    *bool `json:"is_unjoin"`
}
