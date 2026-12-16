package admin

// 本文件实现独立飞书事件回调：验签、加密体解密、token/app/tenant 来源校验、
// url_verification challenge 回显、按 header.event_id 去重并触发目标员工资格复核。
// 回调不经过 BFF 安全门，也不读取或修改 BFF 重放账本；事件记录与资格状态在同一权威事务提交。

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// 回调请求体上限是有界读取的防御性边界；查询超时与批次预算由调用方显式注入。
const (
	_TABLE_EVENTS                  = "admin_events"
	_FEISHU_EVENT_SOURCE           = "feishu"
	_FEISHU_EVENT_CREATED          = "contact.user.created_v3"
	_FEISHU_EVENT_UPDATED          = "contact.user.updated_v3"
	_FEISHU_EVENT_DELETED          = "contact.user.deleted_v3"
	_FEISHU_EVENT_URL_VERIFICATION = "url_verification"
	_FEISHU_DEFAULT_MAX_BODY_BYTES = 1 << 20
	_FEISHU_EVENT_ACK_BODY         = `{"code":0,"msg":"success"}`
)

// FeishuEventServiceOptions 是创建独立飞书回调服务的显式依赖与可注入边界。
type FeishuEventServiceOptions struct {
	Feishu        FeishuOptions          // 归一化后的目标租户与 Gin 自身应用配置
	Secrets       FeishuSecrets          // 已解析的回调 Verification Token 与 Encrypt Key
	Qualification *QualificationService  // 资格证据归并服务，必须已绑定权威事务
	Directory     IDirectory             // 模块定义的通讯录查询端口
	Now           func() time.Time       // 可选受控时钟；为空时使用 time.Now
	NewID         func() (string, error) // 可选内部 ID 生成器；为空时使用密码学随机源
	QueryTimeout  time.Duration          // 单次员工资格查询超时；0 时沿用调用方上下文预算
	MaxBodyBytes  int64                  // 回调原始请求体上限；0 时使用保守默认值
}

// FeishuEventService 处理独立飞书回调；它只使用配置中 Gin 自身应用的来源证据。
type FeishuEventService struct {
	qualification     *QualificationService  // 在同一权威事务内复用资格归并用例
	directory         IDirectory             // 模块定义的通讯录查询端口
	tenantKey         string                 // 目标租户；只接受该租户事件
	appID             string                 // Gin 自身飞书应用 ID
	verificationToken string                 // 回调来源校验令牌；只保存在内存
	encryptKey        string                 // 回调验签与解密密钥；只保存在内存
	now               func() time.Time       // 受控时钟
	newID             func() (string, error) // 事件记录内部 ID 生成器
	queryTimeout      time.Duration          // 单次员工查询期限；0 表示沿用调用方上下文
	maxBodyBytes      int64                  // 原始回调请求体上限
}

// FeishuEventResult 是一次回调处理的供应商格式回执与可观察结果。
type FeishuEventResult struct {
	StatusCode   int                  // 回执 HTTP 状态码
	Body         []byte               // 供应商格式 JSON 响应体
	Challenge    string               // url_verification 回显的 challenge；仅成功挑战非空
	EventID      string               // 已确认事件的 header.event_id；缺失或拒绝时为空
	Duplicate    bool                 // 是否命中同一事件的已提交去重记录
	Outcome      QualificationOutcome // 实际执行的资格归并结果；重复或忽略时为零值
	AuditFailure error                // 权威状态与事件记录已提交后的审计失败
}

// NewFeishuEventService 校验来源凭据与依赖后创建独立回调服务。
func NewFeishuEventService(options FeishuEventServiceOptions) (*FeishuEventService, error) {
	if options.Qualification == nil || options.Qualification.store == nil {
		return nil, eventConfigError("资格合并服务未配置")
	}
	if options.Directory == nil {
		return nil, eventConfigError("通讯录查询端口未配置")
	}
	if !validFeishuConfigText(options.Feishu.TenantKey) {
		return nil, eventConfigError("admin.feishu.tenant_key 未归一化或为空")
	}
	if !validFeishuConfigText(options.Feishu.AppID) {
		return nil, eventConfigError("admin.feishu.app_id 未归一化或为空")
	}
	if strings.TrimSpace(options.Secrets.VerificationToken) == "" {
		return nil, eventConfigError("飞书回调 Verification Token 未配置")
	}
	if strings.TrimSpace(options.Secrets.EncryptKey) == "" {
		return nil, eventConfigError("飞书回调 Encrypt Key 未配置")
	}
	queryTimeout := options.QueryTimeout
	if queryTimeout < 0 {
		return nil, eventConfigError("单次员工资格查询超时不能为负数")
	}
	maxBodyBytes := options.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = _FEISHU_DEFAULT_MAX_BODY_BYTES
	}
	if maxBodyBytes < 0 {
		return nil, eventConfigError("回调请求体上限不能为负数")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	newID := options.NewID
	if newID == nil {
		newID = newQualificationID
	}
	return &FeishuEventService{
		qualification:     options.Qualification,
		directory:         options.Directory,
		tenantKey:         options.Feishu.TenantKey,
		appID:             options.Feishu.AppID,
		verificationToken: options.Secrets.VerificationToken,
		encryptKey:        options.Secrets.EncryptKey,
		now:               now,
		newID:             newID,
		queryTimeout:      queryTimeout,
		maxBodyBytes:      maxBodyBytes,
	}, nil
}

// HandleFeishuEvent 处理一次原始回调请求，验签与来源校验失败时不进入任何业务。
func (s *FeishuEventService) HandleFeishuEvent(
	ctx context.Context,
	request *http.Request,
) (FeishuEventResult, error) {
	if s == nil {
		return feishuInternalFailureResult(),
			uerror.New(pb.ErrorCode_INTERNAL, "处理飞书事件失败: 服务未初始化")
	}
	if request == nil {
		return feishuRejectResult(http.StatusBadRequest, "飞书回调请求为空"), nil
	}
	ctx = nonNilContext(ctx)
	if request.Method != http.MethodPost {
		return feishuRejectResult(http.StatusMethodNotAllowed, "飞书回调只接受 POST"), nil
	}
	body, err := readBoundedBody(request.Body, s.maxBodyBytes)
	if err != nil {
		if errors.Is(err, errFeishuBodyTooLarge) {
			return feishuRejectResult(http.StatusRequestEntityTooLarge, "飞书回调请求体超出上限"), nil
		}
		return feishuRejectResult(http.StatusBadRequest, "读取飞书回调请求体失败"), nil
	}
	if len(body) == 0 {
		return feishuRejectResult(http.StatusBadRequest, "飞书回调请求体为空"), nil
	}
	if !verifyFeishuEventSignature(request, s.encryptKey, body) {
		return feishuRejectResult(http.StatusUnauthorized, "飞书回调验签失败"), nil
	}
	plaintext, err := decryptFeishuEventEnvelope(body, s.encryptKey)
	if err != nil {
		return feishuRejectResult(http.StatusBadRequest, "飞书回调解密失败"), nil
	}
	var envelope feishuEventEnvelope
	if err := json.Unmarshal(plaintext, &envelope); err != nil {
		return feishuRejectResult(http.StatusBadRequest, "飞书回调载荷格式无效"), nil
	}
	return s.handleFeishuEnvelope(ctx, &envelope, feishuTraceID(request))
}

// handleFeishuEnvelope 先完成来源校验，再区分 challenge 与通讯录事件。
func (s *FeishuEventService) handleFeishuEnvelope(
	ctx context.Context,
	envelope *feishuEventEnvelope,
	traceID string,
) (FeishuEventResult, error) {
	if envelope.Type == _FEISHU_EVENT_URL_VERIFICATION && envelope.Challenge != "" {
		if !s.validateFeishuSource(envelope) {
			return feishuRejectResult(http.StatusUnauthorized, "飞书回调来源校验失败"), nil
		}
		return feishuChallengeResult(envelope.Challenge), nil
	}
	if envelope.Header == nil {
		return feishuRejectResult(http.StatusBadRequest, "飞书事件缺少事件头"), nil
	}
	if !s.validateFeishuSource(envelope) {
		return feishuRejectResult(http.StatusUnauthorized, "飞书回调来源校验失败"), nil
	}
	return s.handleFeishuContactEvent(ctx, envelope, traceID)
}

// validateFeishuSource 要求 token、app_id、tenant_key 三者全部出现并匹配 Gin 自身应用配置，
// challenge 与事件使用同一严格来源校验，不因缺失字段降级。
func (s *FeishuEventService) validateFeishuSource(envelope *feishuEventEnvelope) bool {
	tokenValues := []string{envelope.Token}
	appValues := []string{envelope.AppID}
	tenantValues := []string{envelope.TenantKey}
	if envelope.Header != nil {
		tokenValues = append(tokenValues, envelope.Header.Token)
		appValues = append(appValues, envelope.Header.AppID)
		tenantValues = append(tenantValues, envelope.Header.TenantKey)
	}
	if !matchFeishuSourceValue(s.verificationToken, true, tokenValues...) {
		return false
	}
	if !matchFeishuSourceValue(s.appID, true, appValues...) {
		return false
	}
	return matchFeishuSourceValue(s.tenantKey, true, tenantValues...)
}

// matchFeishuSourceValue 要求所有已出现的候选值一致匹配；required 时至少出现一个。
func matchFeishuSourceValue(want string, required bool, values ...string) bool {
	found := false
	for _, value := range values {
		if value == "" {
			continue
		}
		if value != want {
			return false
		}
		found = true
	}
	return found || !required
}

// handleFeishuContactEvent 只处理三种通讯录事件；未知类型或缺少 union_id 仅确认收到。
func (s *FeishuEventService) handleFeishuContactEvent(
	ctx context.Context,
	envelope *feishuEventEnvelope,
	traceID string,
) (FeishuEventResult, error) {
	header := envelope.Header
	eventID := strings.TrimSpace(header.EventID)
	if !validFeishuBoundID(header.EventID) || eventID != header.EventID {
		return feishuRejectResult(http.StatusBadRequest, "飞书事件缺少有效事件 ID"), nil
	}
	eventType := strings.TrimSpace(header.EventType)
	if !isFeishuContactEventType(eventType) {
		return feishuAckResult(eventID, false), nil
	}
	unionID := ""
	if envelope.Event != nil && envelope.Event.Object != nil {
		unionID = envelope.Event.Object.UnionID
	}
	if strings.TrimSpace(unionID) == "" {
		return feishuAckResult(eventID, false), nil
	}
	if !validFeishuBoundID(unionID) || unionID != strings.TrimSpace(unionID) {
		return feishuRejectResult(http.StatusBadRequest, "飞书事件携带无效 union_id"), nil
	}
	meta := feishuEventMeta{
		EventID:    eventID,
		EventType:  eventType,
		UnionID:    unionID,
		OccurredAt: parseFeishuEventTime(header.CreateTime, s.now()),
		TraceID:    traceID,
	}
	return s.processFeishuContactEvent(ctx, meta)
}

// feishuEventMeta 是一次已通过来源校验的通讯录事件最小信息。
type feishuEventMeta struct {
	EventID    string
	EventType  string
	UnionID    string
	OccurredAt time.Time
	TraceID    string
}

// processFeishuContactEvent 先检查重复与依据版本，再在写锁外查询目录，最后按既定依据版本合并。
func (s *FeishuEventService) processFeishuContactEvent(
	ctx context.Context,
	meta feishuEventMeta,
) (FeishuEventResult, error) {
	processed, basisVersion, err := s.readFeishuEventBasis(ctx, meta.EventID, meta.UnionID)
	if err != nil {
		return feishuInternalFailureResult(), err
	}
	if processed {
		return feishuAckResult(meta.EventID, true), nil
	}
	lookupCtx, cancel := s.queryContext(ctx)
	evidence, lookupErr := s.directory.LookupEmployee(lookupCtx, s.tenantKey, meta.UnionID)
	cancel()
	if lookupErr != nil {
		return feishuInternalFailureResult(), uerror.Errorf(
			pb.ErrorCode_QUALIFICATION_UNAVAILABLE,
			"处理飞书事件失败: 查询员工资格失败: %w",
			lookupErr,
		)
	}
	observation := QualificationObservation{
		TenantKey:    s.tenantKey,
		UnionID:      meta.UnionID,
		BasisVersion: basisVersion,
		Evidence:     evidence,
		Source:       _FEISHU_EVENT_SOURCE,
		TraceID:      meta.TraceID,
	}
	if err := validateQualificationObservation(observation); err != nil {
		return feishuInternalFailureResult(), err
	}
	applied, err := s.applyFeishuEvent(ctx, meta, observation)
	if err != nil {
		return feishuInternalFailureResult(), err
	}
	if applied.duplicate {
		return feishuAckResult(meta.EventID, true), nil
	}
	outcome := applied.outcome
	if applied.audit != nil {
		auditErr := s.qualification.appendQualificationAudit(ctx, applied.audit)
		outcome.AuditRecorded = auditErr == nil
		outcome.AuditFailure = auditErr
	}
	result := feishuAckResult(meta.EventID, false)
	result.Outcome = outcome
	result.AuditFailure = outcome.AuditFailure
	return result, nil
}

// queryContext 只在显式注入正超时时派生查询期限，否则沿用调用方上下文预算。
func (s *FeishuEventService) queryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.queryTimeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, s.queryTimeout)
}

// readFeishuEventBasis 在同一权威事务内检查事件去重记录并读取采集前的证据版本。
func (s *FeishuEventService) readFeishuEventBasis(
	ctx context.Context,
	eventID string,
	unionID string,
) (bool, uint64, error) {
	processed := false
	var basisVersion uint64
	err := s.qualification.store.withTenantTx(
		ctx,
		s.tenantKey,
		func(ctx context.Context, tx *tenantTx) error {
			store, err := feishuEventStore(tx)
			if err != nil {
				return err
			}
			existing, err := store.FindFeishuEvent(
				ctx, s.tenantKey, _FEISHU_EVENT_SOURCE, eventID,
			)
			if err != nil {
				return err
			}
			if existing != nil {
				processed = true
				return nil
			}
			account, err := findQualificationAccount(tx.snapshot, s.tenantKey, unionID)
			if err != nil {
				return err
			}
			if account != nil {
				basisVersion = account.EvidenceVersion
			}
			return nil
		},
	)
	if err != nil {
		return false, 0, err
	}
	return processed, basisVersion, nil
}

// feishuEventApplyResult 是一次事件事务中的实际资格归并结果、待追加审计与重复标记。
type feishuEventApplyResult struct {
	outcome   QualificationOutcome
	audit     *pb.AdminAuditModel
	duplicate bool
}

// applyFeishuEvent 在一个权威事务内完成去重复检、资格归并、事件记录并只提交一次。
func (s *FeishuEventService) applyFeishuEvent(
	ctx context.Context,
	meta feishuEventMeta,
	observation QualificationObservation,
) (feishuEventApplyResult, error) {
	var result feishuEventApplyResult
	err := s.qualification.store.withTenantTx(
		ctx,
		s.tenantKey,
		func(ctx context.Context, tx *tenantTx) error {
			store, err := feishuEventStore(tx)
			if err != nil {
				return err
			}
			existing, err := store.FindFeishuEvent(
				ctx, s.tenantKey, _FEISHU_EVENT_SOURCE, meta.EventID,
			)
			if err != nil {
				return err
			}
			if existing != nil {
				result.duplicate = true
				return nil
			}
			change, err := s.qualification.planQualification(
				tx.snapshot, observation, false, tx.readAt,
			)
			if err != nil {
				return err
			}
			if change.changed {
				writer, ok := tx.backend.(IQualificationStateWriter)
				if !ok {
					return uerror.New(
						pb.ErrorCode_INTERNAL,
						"处理飞书事件失败: 权威事务未提供资格写原语",
					)
				}
				if err := persistQualificationChange(ctx, writer, change); err != nil {
					return err
				}
			}
			event, err := s.newFeishuEventRecord(tx.readAt, meta, change)
			if err != nil {
				return err
			}
			if err := store.InsertFeishuEvent(ctx, event); err != nil {
				return err
			}
			result.outcome = qualificationOutcomeFromChange(change)
			result.audit = change.audit
			return nil
		},
	)
	if err != nil {
		return feishuEventApplyResult{}, err
	}
	return result, nil
}

// newFeishuEventRecord 生成只含裁决摘要、不保存原始回调体的事件去重记录。
func (s *FeishuEventService) newFeishuEventRecord(
	readAt time.Time,
	meta feishuEventMeta,
	change *qualificationChange,
) (*pb.AdminEventModel, error) {
	if change == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "记录飞书事件失败: 资格裁决计划缺失")
	}
	id, err := s.newID()
	if err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "生成飞书事件记录 ID 失败: %w", err)
	}
	if !isOpaqueHexID(id) {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "生成飞书事件记录 ID 失败: 非 32 位小写十六进制")
	}
	decision := string(change.decision)
	if decision == "" {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "记录飞书事件失败: 裁决结论为空")
	}
	var evidenceVersion uint64
	if change.after != nil {
		evidenceVersion = change.after.EvidenceVersion
	}
	occurredAt := meta.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = readAt
	}
	return &pb.AdminEventModel{
		Id:              id,
		TenantKey:       s.tenantKey,
		Source:          _FEISHU_EVENT_SOURCE,
		EventId:         meta.EventID,
		SubjectUnionId:  meta.UnionID,
		EventOccurredAt: occurredAt.UTC().UnixMicro(),
		Decision:        decision,
		DecisionReason:  meta.EventType,
		EvidenceVersion: evidenceVersion,
		ProcessedAt:     readAt.UnixMicro(),
		TraceId:         meta.TraceID,
	}, nil
}

// feishuEventStore 取出当前权威事务实现的事件去重读写原语。
func feishuEventStore(tx *tenantTx) (IFeishuEventStore, error) {
	if tx == nil || tx.backend == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "处理飞书事件失败: 权威事务缺失")
	}
	store, ok := tx.backend.(IFeishuEventStore)
	if !ok {
		return nil, uerror.New(
			pb.ErrorCode_INTERNAL,
			"处理飞书事件失败: 权威事务未提供事件去重原语",
		)
	}
	return store, nil
}

// verifyFeishuEventSignature 常量时间比较 hex(SHA256(timestamp + nonce + EncryptKey + raw_body))。
func verifyFeishuEventSignature(request *http.Request, encryptKey string, rawBody []byte) bool {
	timestamp := request.Header.Get("X-Lark-Request-Timestamp")
	nonce := request.Header.Get("X-Lark-Request-Nonce")
	signature := request.Header.Get("X-Lark-Signature")
	if timestamp == "" || nonce == "" || signature == "" {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte(timestamp))
	_, _ = hash.Write([]byte(nonce))
	_, _ = hash.Write([]byte(encryptKey))
	_, _ = hash.Write(rawBody)
	return hmac.Equal(provided, hash.Sum(nil))
}

// decryptFeishuEventEnvelope 解析外层 encrypt 字段后才执行 AES-256-CBC 解密。
func decryptFeishuEventEnvelope(rawBody []byte, encryptKey string) ([]byte, error) {
	var outer struct {
		Encrypt string `json:"encrypt"`
	}
	if err := json.Unmarshal(rawBody, &outer); err != nil {
		return nil, err
	}
	if strings.TrimSpace(outer.Encrypt) == "" {
		return nil, errors.New("飞书回调缺少加密载荷")
	}
	return decryptFeishuEventPayload(outer.Encrypt, encryptKey)
}

// decryptFeishuEventPayload 以 base64、前 16 字节 IV、SHA256(EncryptKey) 与 PKCS#7 解密事件体。
func decryptFeishuEventPayload(encrypted, encryptKey string) ([]byte, error) {
	payload, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return nil, err
	}
	if len(payload) < 2*aes.BlockSize || len(payload)%aes.BlockSize != 0 {
		return nil, errors.New("飞书事件密文长度不合法")
	}
	iv := payload[:aes.BlockSize]
	ciphertext := payload[aes.BlockSize:]
	key := sha256.Sum256([]byte(encryptKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plaintext, ciphertext)
	return unpadFeishuPKCS7(plaintext)
}

// unpadFeishuPKCS7 去除并校验 PKCS#7 填充，填充非法时拒绝整份载荷。
func unpadFeishuPKCS7(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("飞书事件明文为空")
	}
	padding := int(data[len(data)-1])
	if padding <= 0 || padding > aes.BlockSize || padding > len(data) {
		return nil, errors.New("飞书事件 PKCS#7 填充不合法")
	}
	for index := len(data) - padding; index < len(data); index++ {
		if int(data[index]) != padding {
			return nil, errors.New("飞书事件 PKCS#7 填充不合法")
		}
	}
	return data[:len(data)-padding], nil
}

// parseFeishuEventTime 将 header.create_time 毫秒时间戳转换为 UTC 微秒精度时间。
func parseFeishuEventTime(createTime string, fallback time.Time) time.Time {
	trimmed := strings.TrimSpace(createTime)
	if trimmed == "" {
		return fallback.UTC()
	}
	millis, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || millis <= 0 {
		return fallback.UTC()
	}
	return time.UnixMilli(millis).UTC()
}

// feishuTraceID 只保留有界、无控制字符的请求关联标识，用于事件与审计记录。
func feishuTraceID(request *http.Request) string {
	for _, name := range []string{"X-Trace-Id", "X-Request-Id"} {
		value := strings.TrimSpace(request.Header.Get(name))
		if value == "" {
			continue
		}
		if validFeishuBoundID(value) && value == strings.TrimSpace(value) {
			return value
		}
		return ""
	}
	return ""
}

// validFeishuBoundID 判断事件 ID 与 union_id 为非空、有界且无控制字符的 UTF-8 文本。
func validFeishuBoundID(value string) bool {
	if value == "" || !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n\t") {
		return false
	}
	return utf8.RuneCountInString(value) <= _FEISHU_MAX_ID_LENGTH
}

// isFeishuContactEventType 只允许 design §2.5 冻结的三种通讯录事件。
func isFeishuContactEventType(eventType string) bool {
	switch eventType {
	case _FEISHU_EVENT_CREATED, _FEISHU_EVENT_UPDATED, _FEISHU_EVENT_DELETED:
		return true
	default:
		return false
	}
}

func eventConfigError(detail string) error {
	return uerror.New(pb.ErrorCode_INTERNAL, "创建飞书事件服务失败: "+detail)
}

func feishuRejectResult(status int, message string) FeishuEventResult {
	body, err := json.Marshal(map[string]any{"code": status, "msg": message})
	if err != nil {
		return FeishuEventResult{
			StatusCode: http.StatusInternalServerError,
			Body:       []byte(`{"code":500,"msg":"internal error"}`),
		}
	}
	return FeishuEventResult{StatusCode: status, Body: body}
}

func feishuInternalFailureResult() FeishuEventResult {
	return feishuRejectResult(http.StatusInternalServerError, "飞书事件处理失败")
}

func feishuAckResult(eventID string, duplicate bool) FeishuEventResult {
	return FeishuEventResult{
		StatusCode: http.StatusOK,
		Body:       []byte(_FEISHU_EVENT_ACK_BODY),
		EventID:    eventID,
		Duplicate:  duplicate,
	}
}

func feishuChallengeResult(challenge string) FeishuEventResult {
	body, err := json.Marshal(map[string]string{"challenge": challenge})
	if err != nil {
		return feishuRejectResult(http.StatusInternalServerError, "飞书回调 challenge 编码失败")
	}
	return FeishuEventResult{
		StatusCode: http.StatusOK,
		Body:       body,
		Challenge:  challenge,
	}
}

// feishuEventEnvelope 是解密后的飞书回调明文最小结构；未知字段忽略。
type feishuEventEnvelope struct {
	Schema    string             `json:"schema"`
	Type      string             `json:"type"`
	Challenge string             `json:"challenge"`
	Token     string             `json:"token"`
	AppID     string             `json:"app_id"`
	TenantKey string             `json:"tenant_key"`
	Header    *feishuEventHeader `json:"header"`
	Event     *feishuEventBody   `json:"event"`
}

type feishuEventHeader struct {
	EventID    string `json:"event_id"`
	EventType  string `json:"event_type"`
	CreateTime string `json:"create_time"`
	Token      string `json:"token"`
	AppID      string `json:"app_id"`
	TenantKey  string `json:"tenant_key"`
}

type feishuEventBody struct {
	Object *feishuEventObject `json:"object"`
}

type feishuEventObject struct {
	UnionID string `json:"union_id"`
}

// IFeishuEventStore 是可信飞书事件去重记录与查询的权威事务原语，由 admin 权威事务实现。
type IFeishuEventStore interface {
	// FindFeishuEvent 按（租户、来源、事件 ID）读取已提交事件记录；不存在时返回 nil, nil。
	FindFeishuEvent(
		ctx context.Context,
		tenantKey, source, eventID string,
	) (*pb.AdminEventModel, error)
	// InsertFeishuEvent 在权威事务内插入事件记录，由唯一键约束拒绝重复。
	InsertFeishuEvent(ctx context.Context, event *pb.AdminEventModel) error
}

// eventRow 是 admin_events 的 SQL 读写行，时间经 dbTime 与 UTC Unix 微秒互转。
type eventRow struct {
	Id              string
	TenantKey       string
	Source          string
	EventId         string
	SubjectUnionId  string
	EventOccurredAt dbTime
	Decision        string
	DecisionReason  string
	EvidenceVersion uint64
	ProcessedAt     dbTime
	TraceId         string
}

func eventRowFromModel(event *pb.AdminEventModel) eventRow {
	return eventRow{
		Id:              event.Id,
		TenantKey:       event.TenantKey,
		Source:          event.Source,
		EventId:         event.EventId,
		SubjectUnionId:  event.SubjectUnionId,
		EventOccurredAt: dbTime(event.EventOccurredAt),
		Decision:        event.Decision,
		DecisionReason:  event.DecisionReason,
		EvidenceVersion: event.EvidenceVersion,
		ProcessedAt:     dbTime(event.ProcessedAt),
		TraceId:         event.TraceId,
	}
}

func (r *eventRow) toModel() *pb.AdminEventModel {
	return &pb.AdminEventModel{
		Id:              r.Id,
		TenantKey:       r.TenantKey,
		Source:          r.Source,
		EventId:         r.EventId,
		SubjectUnionId:  r.SubjectUnionId,
		EventOccurredAt: int64(r.EventOccurredAt),
		Decision:        r.Decision,
		DecisionReason:  r.DecisionReason,
		EvidenceVersion: r.EvidenceVersion,
		ProcessedAt:     int64(r.ProcessedAt),
		TraceId:         r.TraceId,
	}
}

var _ IFeishuEventStore = (*gormTenantTransaction)(nil)

// FindFeishuEvent 以参数化查询读取事件去重记录；写事务在 MySQL 上追加当前读行锁。
func (t *gormTenantTransaction) FindFeishuEvent(
	ctx context.Context,
	tenantKey, source, eventID string,
) (*pb.AdminEventModel, error) {
	query := t.tx.WithContext(ctx).
		Table(_TABLE_EVENTS).
		Where("tenant_key = ? AND source = ? AND event_id = ?", tenantKey, source, eventID)
	if t.useRowLocks {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row eventRow
	result := query.Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取飞书事件记录失败: %w", result.Error)
	}
	return row.toModel(), nil
}

// InsertFeishuEvent 在 authoritative transaction 内插入事件记录，并保留唯一键约束冲突。
func (t *gormTenantTransaction) InsertFeishuEvent(
	ctx context.Context,
	event *pb.AdminEventModel,
) error {
	if event == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "写入飞书事件记录失败: 事件记录为空")
	}
	row := eventRowFromModel(event)
	if err := t.tx.WithContext(ctx).Table(_TABLE_EVENTS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入飞书事件记录失败: %w", err)
	}
	return nil
}
