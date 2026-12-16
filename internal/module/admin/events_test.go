package admin

// 本文件覆盖独立飞书事件回调的验签、解密、来源校验、challenge、去重与资格复核触发。
// 只使用进程内 HTTP 请求、合成加密载荷、受控时钟和事务/目录替身，不连接真实飞书。

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/protobuf/pb"
)

const (
	eventTestTenant            = "tenant_event"
	eventTestAppID             = "cli_event"
	eventTestVerificationToken = "verify-token-event"
	eventTestEncryptKey        = "encrypt-key-event"
	eventTestPath              = "/feishu/events"
	eventTestTimestamp         = "1765958400"
	eventTestNonce             = "nonce-event"
	eventTestUnion             = "on_event"
)

func eventTestNow() time.Time {
	return time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
}

// eventTestClock 是可推进的受控时钟。
type eventTestClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回受控时钟当前时间。
func (c *eventTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// eventTestIDs 生成确定性 32 位小写十六进制内部 ID。
type eventTestIDs struct {
	next atomic.Uint64
}

// Next 返回下一个确定性内部 ID。
func (g *eventTestIDs) Next() (string, error) {
	return fmt.Sprintf("%032x", g.next.Add(1)), nil
}

// eventTestSeal 以 SHA256(EncryptKey)、前 16 字节随机 IV 和 AES-256-CBC PKCS#7 包装合成密文。
// 测试固定 IV 仅用于可重复向量，不是生产实现。
func eventTestSeal(t *testing.T, plaintext []byte) []byte {
	t.Helper()
	iv := bytes.Repeat([]byte{0x31}, aes.BlockSize)
	key := sha256.Sum256([]byte(eventTestEncryptKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatalf("aes.NewCipher() error = %v", err)
	}
	padding := aes.BlockSize - len(plaintext)%aes.BlockSize
	padded := make([]byte, 0, len(plaintext)+padding)
	padded = append(padded, plaintext...)
	padded = append(padded, bytes.Repeat([]byte{byte(padding)}, padding)...)
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, padded)
	payload := append(append([]byte{}, iv...), encrypted...)
	envelope, err := json.Marshal(map[string]string{
		"encrypt": base64.StdEncoding.EncodeToString(payload),
	})
	if err != nil {
		t.Fatalf("编码事件密文信封失败: %v", err)
	}
	return envelope
}

// eventTestSign 按 design §2.5 计算 hex(SHA256(timestamp + nonce + EncryptKey + raw_body))。
func eventTestSign(timestamp, nonce, encryptKey string, body []byte) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(timestamp))
	_, _ = hash.Write([]byte(nonce))
	_, _ = hash.Write([]byte(encryptKey))
	_, _ = hash.Write(body)
	return hex.EncodeToString(hash.Sum(nil))
}

// eventTestEnvelope 把明文载荷加密、签名并包装为独立回调 HTTP 请求。
func eventTestEnvelope(t *testing.T, plaintext []byte) *http.Request {
	t.Helper()
	body := eventTestSeal(t, plaintext)
	request := httptest.NewRequest(http.MethodPost, eventTestPath, bytes.NewReader(body))
	request.Header.Set("X-Lark-Request-Timestamp", eventTestTimestamp)
	request.Header.Set("X-Lark-Request-Nonce", eventTestNonce)
	request.Header.Set("X-Lark-Signature",
		eventTestSign(eventTestTimestamp, eventTestNonce, eventTestEncryptKey, body))
	return request
}

// eventTestSignedRequest 用给定原始请求体和签名构造请求。
func eventTestSignedRequest(t *testing.T, body []byte, signature string) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, eventTestPath, bytes.NewReader(body))
	request.Header.Set("X-Lark-Request-Timestamp", eventTestTimestamp)
	request.Header.Set("X-Lark-Request-Nonce", eventTestNonce)
	request.Header.Set("X-Lark-Signature", signature)
	return request
}

// eventTestPlaintext 将环境对象编码为 JSON 明文。
func eventTestPlaintext(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("编码事件明文失败: %v", err)
	}
	return encoded
}

// eventTestAssertResultBody 断言回调回执的 code/msg 公开字段，并确认不泄漏密钥或内部细节。
func eventTestAssertResultBody(
	t *testing.T,
	label string,
	result FeishuEventResult,
	wantCode int,
	wantMsg string,
) {
	t.Helper()
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		t.Fatalf("%s: 解析回执 JSON 失败: %v; body = %s", label, err, result.Body)
	}
	if payload.Code != wantCode {
		t.Errorf("%s: 回执 code = %d; want %d; body = %s",
			label, payload.Code, wantCode, result.Body)
	}
	if payload.Msg != wantMsg {
		t.Errorf("%s: 回执 msg = %q; want %q; body = %s",
			label, payload.Msg, wantMsg, result.Body)
	}
	body := string(result.Body)
	for _, secret := range []string{
		eventTestVerificationToken, eventTestEncryptKey, eventTestAppID,
	} {
		if strings.Contains(body, secret) {
			t.Errorf("%s: 回执 body 泄漏敏感值 %q: %s", label, secret, result.Body)
		}
	}
}

// eventTestBaseEnvelope 构造带 header 的 v2 通讯录事件明文。
func eventTestBaseEnvelope(eventType, eventID, unionID string) map[string]any {
	return map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"event_id":    eventID,
			"event_type":  eventType,
			"create_time": "1765958400000",
			"token":       eventTestVerificationToken,
			"app_id":      eventTestAppID,
			"tenant_key":  eventTestTenant,
		},
		"event": map[string]any{
			"object": map[string]any{"union_id": unionID},
		},
	}
}

// eventTestChallengeEnvelope 按冻结契约构造携带 challenge、token、app_id 与 tenant_key 的明文。
func eventTestChallengeEnvelope(challenge string) map[string]any {
	return map[string]any{
		"challenge":  challenge,
		"token":      eventTestVerificationToken,
		"app_id":     eventTestAppID,
		"tenant_key": eventTestTenant,
		"type":       "url_verification",
	}
}

// eventTestState 是事务替身的已提交内存状态。
type eventTestState struct {
	accounts  map[string]*pb.AdminAccountModel
	groups    map[string]*pb.AdminRoleGroupModel
	members   map[string]*pb.AdminGroupMemberModel
	delegates map[string]*pb.AdminGroupDelegateModel
	audits    map[string]*pb.AdminAuditModel
	events    map[string]*pb.AdminEventModel
}

func newEventTestState() *eventTestState {
	return &eventTestState{
		accounts:  make(map[string]*pb.AdminAccountModel),
		groups:    make(map[string]*pb.AdminRoleGroupModel),
		members:   make(map[string]*pb.AdminGroupMemberModel),
		delegates: make(map[string]*pb.AdminGroupDelegateModel),
		audits:    make(map[string]*pb.AdminAuditModel),
		events:    make(map[string]*pb.AdminEventModel),
	}
}

func eventTestMemberKey(tenantKey, groupID, accountID string) string {
	return tenantKey + "|" + groupID + "|" + accountID
}

func eventTestEventKey(tenantKey, source, eventID string) string {
	return tenantKey + "|" + source + "|" + eventID
}

func (s *eventTestState) clone() *eventTestState {
	cloned := newEventTestState()
	for key, account := range s.accounts {
		cloned.accounts[key] = proto.Clone(account).(*pb.AdminAccountModel)
	}
	for key, group := range s.groups {
		cloned.groups[key] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	}
	for key, member := range s.members {
		cloned.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	}
	for key, delegate := range s.delegates {
		cloned.delegates[key] = proto.Clone(delegate).(*pb.AdminGroupDelegateModel)
	}
	for key, audit := range s.audits {
		cloned.audits[key] = proto.Clone(audit).(*pb.AdminAuditModel)
	}
	for key, event := range s.events {
		cloned.events[key] = proto.Clone(event).(*pb.AdminEventModel)
	}
	return cloned
}

// eventTestDB 实现租户事务、资格写原语和事件存储原语；写事务持有互斥锁模拟租户串行化。
type eventTestDB struct {
	mu                    sync.Mutex
	state                 *eventTestState
	callsMu               sync.Mutex
	calls                 []string
	failInsertEventOnce   bool
	failUpdateAccountOnce bool
	failCommitOnce        bool
	auditErr              error
}

var _ ITenantTransactionOpener = (*eventTestDB)(nil)

func (f *eventTestDB) record(event string) {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	f.calls = append(f.calls, event)
}

func (f *eventTestDB) callSnapshot() []string {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	return append([]string(nil), f.calls...)
}

// BeginTenantTransaction 开启只读快照或持锁写事务替身。
func (f *eventTestDB) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if readOnly {
		f.mu.Lock()
		state := f.state.clone()
		f.mu.Unlock()
		f.record("begin-read")
		return &eventTestTx{owner: f, state: state, readOnly: true}, nil
	}
	f.mu.Lock()
	f.record("begin-write")
	return &eventTestTx{owner: f, state: f.state.clone()}, nil
}

// eventTestTx 是暂存事务；写事务在提交前保持互斥锁，回滚丢弃暂存修改。
type eventTestTx struct {
	owner    *eventTestDB
	state    *eventTestState
	readOnly bool
	done     bool
}

var (
	_ ITenantTransaction        = (*eventTestTx)(nil)
	_ IQualificationStateWriter = (*eventTestTx)(nil)
	_ IFeishuEventStore         = (*eventTestTx)(nil)
)

// LockTenant 记录取锁；写事务的互斥锁已在开启事务时持有。
func (t *eventTestTx) LockTenant(context.Context, string, time.Time) error {
	t.owner.record("lock")
	return nil
}

// ReadAuthoritative 从暂存状态构造以受控读取时间为准的权威快照。
func (t *eventTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	t.owner.record("snapshot")
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range t.state.accounts {
		if account.TenantKey == tenant {
			snapshot.Accounts = append(snapshot.Accounts, account)
		}
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool { return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id })
	for _, group := range t.state.groups {
		if group.TenantKey == tenant {
			snapshot.RoleGroups = append(snapshot.RoleGroups, group)
		}
	}
	sort.Slice(snapshot.RoleGroups, func(i, j int) bool { return snapshot.RoleGroups[i].Id < snapshot.RoleGroups[j].Id })
	for _, member := range t.state.members {
		if member.TenantKey == tenant {
			snapshot.GroupMembers = append(snapshot.GroupMembers, member)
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
			snapshot.GroupDelegates = append(snapshot.GroupDelegates, delegate)
		}
	}
	sort.Slice(snapshot.GroupDelegates, func(i, j int) bool {
		left, right := snapshot.GroupDelegates[i], snapshot.GroupDelegates[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.AccountId < right.AccountId
	})
	return snapshot, nil
}

// AppendAudit 在暂存审计中追加记录或返回注入失败。
func (t *eventTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	t.owner.record("append-audit")
	if t.owner.auditErr != nil {
		return t.owner.auditErr
	}
	if _, exists := t.state.audits[audit.Id]; exists {
		return errors.New("测试替身：审计 ID 重复")
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 发布暂存状态并释放写事务互斥锁；可注入一次提交失败模拟结果未知。
func (t *eventTestTx) Commit(context.Context) error {
	t.owner.record("commit")
	if t.done {
		return errors.New("测试替身：事务已结束")
	}
	if !t.readOnly {
		if t.owner.failCommitOnce {
			t.owner.failCommitOnce = false
			t.done = true
			t.owner.mu.Unlock()
			return errors.New("测试替身：注入提交失败")
		}
		t.owner.state = t.state.clone()
		t.done = true
		t.owner.mu.Unlock()
		return nil
	}
	t.done = true
	return nil
}

// Rollback 丢弃暂存状态并释放写事务互斥锁。
func (t *eventTestTx) Rollback(context.Context) error {
	t.owner.record("rollback")
	if t.done {
		return nil
	}
	t.done = true
	if !t.readOnly {
		t.owner.mu.Unlock()
	}
	return nil
}

// InsertAccount 在暂存状态中插入账号。
func (t *eventTestTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("insert-account")
	if _, exists := t.state.accounts[account.Id]; exists {
		return errors.New("测试替身：账号 ID 重复")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// UpdateAccount 在暂存状态中覆盖账号；可注入一次失败。
func (t *eventTestTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("update-account")
	if t.owner.failUpdateAccountOnce {
		t.owner.failUpdateAccountOnce = false
		return errors.New("测试替身：注入账号更新失败")
	}
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试替身：更新目标账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态中新增组成员绑定。
func (t *eventTestTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	t.owner.record("insert-member")
	key := eventTestMemberKey(member.TenantKey, member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 在暂存状态中删除组成员绑定。
func (t *eventTestTx) DeleteGroupMember(_ context.Context, tenantKey, groupID, accountID string) error {
	t.owner.record("delete-member")
	key := eventTestMemberKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 在暂存状态中删除组委派。
func (t *eventTestTx) DeleteGroupDelegate(_ context.Context, tenantKey, groupID, accountID string) error {
	t.owner.record("delete-delegate")
	key := eventTestMemberKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试替身：待删除委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 在暂存状态中推进组委派版本。
func (t *eventTestTx) UpdateRoleGroupDelegationVersion(
	_ context.Context,
	tenantKey, groupID string,
	version uint64,
	updatedAt int64,
) error {
	t.owner.record("update-delegation-version")
	group, exists := t.state.groups[groupID]
	if !exists || group.TenantKey != tenantKey {
		return errors.New("测试替身：待更新角色组不存在")
	}
	updated := proto.Clone(group).(*pb.AdminRoleGroupModel)
	updated.DelegationVersion = version
	updated.UpdatedAt = updatedAt
	t.state.groups[groupID] = updated
	return nil
}

// FindFeishuEvent 在暂存状态中按（租户、来源、事件 ID）读取事件记录。
func (t *eventTestTx) FindFeishuEvent(
	_ context.Context,
	tenantKey, source, eventID string,
) (*pb.AdminEventModel, error) {
	t.owner.record("find-event")
	event := t.state.events[eventTestEventKey(tenantKey, source, eventID)]
	if event == nil {
		return nil, nil
	}
	return proto.Clone(event).(*pb.AdminEventModel), nil
}

// InsertFeishuEvent 在暂存状态中插入唯一事件记录；可注入一次失败。
func (t *eventTestTx) InsertFeishuEvent(_ context.Context, event *pb.AdminEventModel) error {
	t.owner.record("insert-event")
	if t.owner.failInsertEventOnce {
		t.owner.failInsertEventOnce = false
		return errors.New("测试替身：注入事件写入失败")
	}
	key := eventTestEventKey(event.TenantKey, event.Source, event.EventId)
	if _, exists := t.state.events[key]; exists {
		return errors.New("测试替身：事件唯一键冲突")
	}
	t.state.events[key] = proto.Clone(event).(*pb.AdminEventModel)
	return nil
}

// eventTestDirectory 是 IDirectory 的并发安全替身，可注入证据、错误与并发屏障钩子。
type eventTestDirectory struct {
	mu       sync.Mutex
	evidence DirectoryEvidence
	err      error
	calls    int
	tenants  []string
	unions   []string
	hook     func(ctx context.Context, tenantKey, unionID string) error
}

var _ IDirectory = (*eventTestDirectory)(nil)

// LookupEmployee 记录调用并返回预设证据或注入错误。
func (d *eventTestDirectory) LookupEmployee(
	ctx context.Context,
	tenantKey, unionID string,
) (DirectoryEvidence, error) {
	d.mu.Lock()
	d.calls++
	d.tenants = append(d.tenants, tenantKey)
	d.unions = append(d.unions, unionID)
	hook := d.hook
	evidence := d.evidence
	err := d.err
	d.mu.Unlock()
	if hook != nil {
		if hookErr := hook(ctx, tenantKey, unionID); hookErr != nil {
			return DirectoryEvidence{}, hookErr
		}
	}
	return evidence, err
}

func (d *eventTestDirectory) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *eventTestDirectory) setEvidence(evidence DirectoryEvidence) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.evidence = evidence
}

func (d *eventTestDirectory) setError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func (d *eventTestDirectory) setHook(hook func(context.Context, string, string) error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hook = hook
}

// eventTestEnv 聚合一次回调测试的时钟、替身、资格服务和事件服务。
type eventTestEnv struct {
	t             *testing.T
	clock         *eventTestClock
	ids           *eventTestIDs
	db            *eventTestDB
	store         *adminStore
	qualification *QualificationService
	directory     *eventTestDirectory
	service       *FeishuEventService
}

func eventTestAccount(unionID string, qualification pb.AdminQualificationState) *pb.AdminAccountModel {
	return &pb.AdminAccountModel{
		Id:                 "000000000000000000000000000000a1",
		TenantKey:          eventTestTenant,
		UnionId:            unionID,
		QualificationState: qualification,
		SuperAdminState:    pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		LastVerifiedAt:     eventTestNow().Add(-time.Minute).UnixMicro(),
		EvidenceVersion:    1,
		BindingVersion:     1,
		CreatedAt:          eventTestNow().Add(-time.Hour).UnixMicro(),
		UpdatedAt:          eventTestNow().Add(-time.Minute).UnixMicro(),
	}
}

func eventTestEmploymentEvidence(
	unionID string,
	outcome EmploymentOutcome,
	attribution TenureAttribution,
) DirectoryEvidence {
	return DirectoryEvidence{
		TenantKey: eventTestTenant,
		UnionID:   unionID,
		Employment: EmploymentEvidence{
			Outcome:     outcome,
			Attribution: attribution,
		},
	}
}

func eventTestActiveEvidence(unionID string) DirectoryEvidence {
	return eventTestEmploymentEvidence(unionID, EmploymentActive, TenureAttributionUnknown)
}

func newEventTestEnv(t *testing.T, accounts ...*pb.AdminAccountModel) *eventTestEnv {
	t.Helper()
	state := newEventTestState()
	for _, account := range accounts {
		state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	}
	db := &eventTestDB{state: state}
	clock := &eventTestClock{now: eventTestNow()}
	ids := &eventTestIDs{}
	store, err := newAdminStore(db, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	directory := &eventTestDirectory{evidence: eventTestActiveEvidence(eventTestUnion)}
	qualification, err := newQualificationService(store, directory)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	qualification.newID = ids.Next
	service, err := NewFeishuEventService(FeishuEventServiceOptions{
		Feishu:        FeishuOptions{TenantKey: eventTestTenant, AppID: eventTestAppID},
		Secrets:       FeishuSecrets{VerificationToken: eventTestVerificationToken, EncryptKey: eventTestEncryptKey},
		Qualification: qualification,
		Directory:     directory,
		Now:           clock.Now,
		NewID:         ids.Next,
	})
	if err != nil {
		t.Fatalf("NewFeishuEventService() error = %v", err)
	}
	return &eventTestEnv{
		t:             t,
		clock:         clock,
		ids:           ids,
		db:            db,
		store:         store,
		qualification: qualification,
		directory:     directory,
		service:       service,
	}
}

func (e *eventTestEnv) account(unionID string) *pb.AdminAccountModel {
	e.db.mu.Lock()
	defer e.db.mu.Unlock()
	for _, account := range e.db.state.accounts {
		if account.TenantKey == eventTestTenant && account.UnionId == unionID {
			return proto.Clone(account).(*pb.AdminAccountModel)
		}
	}
	return nil
}

func (e *eventTestEnv) events() []*pb.AdminEventModel {
	e.db.mu.Lock()
	defer e.db.mu.Unlock()
	result := make([]*pb.AdminEventModel, 0, len(e.db.state.events))
	for _, event := range e.db.state.events {
		result = append(result, proto.Clone(event).(*pb.AdminEventModel))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].EventId < result[j].EventId })
	return result
}

func (e *eventTestEnv) audits() []*pb.AdminAuditModel {
	e.db.mu.Lock()
	defer e.db.mu.Unlock()
	result := make([]*pb.AdminAuditModel, 0, len(e.db.state.audits))
	for _, audit := range e.db.state.audits {
		result = append(result, proto.Clone(audit).(*pb.AdminAuditModel))
	}
	return result
}

func (e *eventTestEnv) send(plaintext []byte) (FeishuEventResult, error) {
	e.t.Helper()
	return e.service.HandleFeishuEvent(context.Background(), eventTestEnvelope(e.t, plaintext))
}

func eventTestAssertAccountEqual(t *testing.T, got, want *pb.AdminAccountModel) {
	t.Helper()
	if !proto.Equal(got, want) {
		t.Errorf("账号 = %+v; want %+v", got, want)
	}
}

// Test_HandleFeishuEvent_RejectsUntrustedRequests 核对验签、解密和来源校验失败均无业务副作用。
func Test_HandleFeishuEvent_RejectsUntrustedRequests(t *testing.T) {
	validPlaintext := eventTestPlaintext(
		t,
		eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion),
	)
	wrongApp := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	wrongApp["header"].(map[string]any)["app_id"] = "cli_other"
	wrongTenant := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	wrongTenant["header"].(map[string]any)["tenant_key"] = "tenant_other"
	wrongToken := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	wrongToken["header"].(map[string]any)["token"] = "wrong-token"
	missingToken := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	delete(missingToken["header"].(map[string]any), "token")
	missingApp := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	delete(missingApp["header"].(map[string]any), "app_id")
	missingTenant := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-reject", eventTestUnion)
	delete(missingTenant["header"].(map[string]any), "tenant_key")
	missingEventID := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "", eventTestUnion)
	challengeWrongToken := eventTestChallengeEnvelope("challenge-reject")
	challengeWrongToken["token"] = "wrong-token"
	challengeWrongApp := eventTestChallengeEnvelope("challenge-reject")
	challengeWrongApp["app_id"] = "cli_other"
	challengeWrongTenant := eventTestChallengeEnvelope("challenge-reject")
	challengeWrongTenant["tenant_key"] = "tenant_other"
	challengeMissingApp := eventTestChallengeEnvelope("challenge-reject")
	delete(challengeMissingApp, "app_id")
	challengeMissingTenant := eventTestChallengeEnvelope("challenge-reject")
	delete(challengeMissingTenant, "tenant_key")

	cases := []struct {
		name       string
		build      func(*testing.T) *http.Request
		wantStatus int
		wantMsg    string
	}{
		{
			name: "[BR-21/AC-56] 缺少验签头时拒绝且不进入业务",
			build: func(t *testing.T) *http.Request {
				body := eventTestSeal(t, validPlaintext)
				return httptest.NewRequest(http.MethodPost, eventTestPath, bytes.NewReader(body))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调验签失败",
		},
		{
			name: "[BR-21/AC-56] 缺少签名头时拒绝",
			build: func(t *testing.T) *http.Request {
				body := eventTestSeal(t, validPlaintext)
				request := httptest.NewRequest(http.MethodPost, eventTestPath, bytes.NewReader(body))
				request.Header.Set("X-Lark-Request-Timestamp", eventTestTimestamp)
				request.Header.Set("X-Lark-Request-Nonce", eventTestNonce)
				return request
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调验签失败",
		},
		{
			name: "[BR-21/AC-56] 签名与请求体不匹配时拒绝且不进入业务",
			build: func(t *testing.T) *http.Request {
				body := eventTestSeal(t, validPlaintext)
				return eventTestSignedRequest(t, body, strings.Repeat("0", 64))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调验签失败",
		},
		{
			name: "[BR-21/AC-56] 验签失败先于解密且不回显 challenge",
			build: func(t *testing.T) *http.Request {
				body := []byte(`{"encrypt":"%%%not-base64"}`)
				request := eventTestSignedRequest(t, body, strings.Repeat("0", 64))
				return request
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调验签失败",
		},
		{
			name: "[BR-21/AC-56] 合法签名但请求体不是 JSON 时拒绝",
			build: func(t *testing.T) *http.Request {
				body := []byte("not-json")
				return eventTestSignedRequest(
					t, body,
					eventTestSign(eventTestTimestamp, eventTestNonce, eventTestEncryptKey, body),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书回调解密失败",
		},
		{
			name: "[BR-21/AC-56] 合法签名但缺少 encrypt 时拒绝",
			build: func(t *testing.T) *http.Request {
				body := []byte(`{}`)
				return eventTestSignedRequest(
					t, body,
					eventTestSign(eventTestTimestamp, eventTestNonce, eventTestEncryptKey, body),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书回调解密失败",
		},
		{
			name: "[BR-21/AC-56] 合法签名但 encrypt 非 base64 时拒绝",
			build: func(t *testing.T) *http.Request {
				body := []byte(`{"encrypt":"%%%not-base64"}`)
				return eventTestSignedRequest(
					t, body,
					eventTestSign(eventTestTimestamp, eventTestNonce, eventTestEncryptKey, body),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书回调解密失败",
		},
		{
			name: "[BR-21/AC-56] 合法签名但密文不足一个分组时拒绝",
			build: func(t *testing.T) *http.Request {
				payload := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, aes.BlockSize))
				body, err := json.Marshal(map[string]string{"encrypt": payload})
				if err != nil {
					t.Fatalf("编码密文信封失败: %v", err)
				}
				return eventTestSignedRequest(
					t, body,
					eventTestSign(eventTestTimestamp, eventTestNonce, eventTestEncryptKey, body),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书回调解密失败",
		},
		{
			name: "[BR-21/AC-56] 合法签名但解密结果不是 JSON 时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, []byte("not-json"))
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书回调载荷格式无效",
		},
		{
			name: "[BR-21/AC-56] 明文 token 不匹配时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, wrongToken))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 明文 app_id 不匹配时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, wrongApp))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 明文 tenant_key 不匹配时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, wrongTenant))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 事件缺少 token 时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, missingToken))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 事件缺少 app_id 时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, missingApp))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 事件缺少 tenant_key 时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, missingTenant))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 挑战 token 不匹配时不回显 challenge",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, challengeWrongToken))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 挑战 app_id 不匹配时不回显 challenge",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, challengeWrongApp))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 挑战 tenant_key 不匹配时不回显 challenge",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, challengeWrongTenant))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 挑战缺少 app_id 时拒绝且不回显 challenge",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, challengeMissingApp))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 挑战缺少 tenant_key 时拒绝且不回显 challenge",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, challengeMissingTenant))
			},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "飞书回调来源校验失败",
		},
		{
			name: "[BR-21/AC-56] 事件缺少 header.event_id 时拒绝",
			build: func(t *testing.T) *http.Request {
				return eventTestEnvelope(t, eventTestPlaintext(t, missingEventID))
			},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "飞书事件缺少有效事件 ID",
		},
		{
			name: "[BR-21/AC-56] 非 POST 方法拒绝且不进入业务",
			build: func(t *testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, eventTestPath, nil)
			},
			wantStatus: http.StatusMethodNotAllowed,
			wantMsg:    "飞书回调只接受 POST",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newEventTestEnv(t, eventTestAccount(eventTestUnion, pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
			before := env.account(eventTestUnion)
			request := tc.build(t)
			result, err := env.service.HandleFeishuEvent(context.Background(), request)
			if err != nil {
				t.Errorf("HandleFeishuEvent() error = %v; want nil（拒绝由回执表达）", err)
			}
			if result.StatusCode != tc.wantStatus {
				t.Errorf("StatusCode = %d; want %d; body = %s",
					result.StatusCode, tc.wantStatus, result.Body)
			}
			eventTestAssertResultBody(t, tc.name, result, tc.wantStatus, tc.wantMsg)
			if result.Challenge != "" {
				t.Errorf("Challenge = %q; want 空（拒绝不得回显 challenge）", result.Challenge)
			}
			if strings.Contains(string(result.Body), "challenge-reject") {
				t.Errorf("拒绝响应体 = %s; want 不含 challenge 原文", result.Body)
			}
			if env.directory.callCount() != 0 {
				t.Errorf("目录查询次数 = %d; want 0", env.directory.callCount())
			}
			if records := env.events(); len(records) != 0 {
				t.Errorf("事件记录数 = %d; want 0", len(records))
			}
			if audits := env.audits(); len(audits) != 0 {
				t.Errorf("审计记录数 = %d; want 0", len(audits))
			}
			if calls := env.db.callSnapshot(); len(calls) != 0 {
				t.Errorf("事务调用 = %v; want 0（拒绝不得进入业务）", calls)
			}
			eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		})
	}
	t.Run("[BR-21/AC-56] 超过有界请求体上限时拒绝且不进入业务", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion, pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.service.maxBodyBytes = 32
		result, err := env.send(eventTestPlaintext(
			t, eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-large", eventTestUnion),
		))
		if err != nil {
			t.Errorf("HandleFeishuEvent() error = %v; want nil", err)
		}
		if result.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("StatusCode = %d; want %d", result.StatusCode, http.StatusRequestEntityTooLarge)
		}
		eventTestAssertResultBody(
			t, "超限请求体", result,
			http.StatusRequestEntityTooLarge, "飞书回调请求体超出上限",
		)
		if env.directory.callCount() != 0 || len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("超限请求产生副作用: directory=%d events=%d audits=%d; want 0/0/0",
				env.directory.callCount(), len(env.events()), len(env.audits()))
		}
		if calls := env.db.callSnapshot(); len(calls) != 0 {
			t.Errorf("事务调用 = %v; want 0", calls)
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
	})
}

// Test_HandleFeishuEvent_VerificationChallenge 核对可信 challenge 在验签解密与来源校验后才回显。
func Test_HandleFeishuEvent_VerificationChallenge(t *testing.T) {
	t.Run("[BR-21] 验签解密并通过 token/app_id/tenant_key 校验后原样回显 challenge", func(t *testing.T) {
		env := newEventTestEnv(t)
		const challenge = "challenge-验证-123"
		result, err := env.send(eventTestPlaintext(t, eventTestChallengeEnvelope(challenge)))
		if err != nil {
			t.Fatalf("HandleFeishuEvent() error = %v; want nil", err)
		}
		if result.StatusCode != http.StatusOK {
			t.Fatalf("StatusCode = %d; want 200; body = %s", result.StatusCode, result.Body)
		}
		if result.Challenge != challenge {
			t.Errorf("Challenge = %q; want %q", result.Challenge, challenge)
		}
		var payload map[string]any
		if err := json.Unmarshal(result.Body, &payload); err != nil {
			t.Fatalf("解析 challenge 响应失败: %v; body = %s", err, result.Body)
		}
		if len(payload) != 1 || payload["challenge"] != challenge {
			t.Errorf("challenge 响应 = %v; want 仅原样回显 challenge", payload)
		}
		if env.directory.callCount() != 0 || len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("challenge 产生副作用: directory=%d events=%d audits=%d; want 0/0/0",
				env.directory.callCount(), len(env.events()), len(env.audits()))
		}
		if calls := env.db.callSnapshot(); len(calls) != 0 {
			t.Errorf("challenge 事务调用 = %v; want 0", calls)
		}
	})
	t.Run("[BR-21] 挑战缺少 app_id 或 tenant_key 时不回显 challenge", func(t *testing.T) {
		for _, field := range []string{"app_id", "tenant_key"} {
			env := newEventTestEnv(t)
			plaintext := eventTestChallengeEnvelope("challenge-missing-source")
			delete(plaintext, field)
			result, err := env.send(eventTestPlaintext(t, plaintext))
			if err != nil {
				t.Fatalf("挑战缺少 %s 时 HandleFeishuEvent() error = %v; want nil", field, err)
			}
			if result.StatusCode != http.StatusUnauthorized {
				t.Errorf("挑战缺少 %s 时 StatusCode = %d; want 401", field, result.StatusCode)
			}
			if result.Challenge != "" ||
				strings.Contains(string(result.Body), "challenge-missing-source") {
				t.Errorf("挑战缺少 %s 时回显了 challenge: %q / body=%s",
					field, result.Challenge, result.Body)
			}
			eventTestAssertResultBody(
				t, "挑战缺少 "+field, result,
				http.StatusUnauthorized, "飞书回调来源校验失败",
			)
			if env.directory.callCount() != 0 || len(env.events()) != 0 {
				t.Errorf("挑战缺少 %s 时产生业务调用: directory=%d events=%d",
					field, env.directory.callCount(), len(env.events()))
			}
		}
	})
}

// Test_HandleFeishuEvent_TrustedContactEvents 核对三种通讯录事件触发一次复核并写入同一事务事件记录。
func Test_HandleFeishuEvent_TrustedContactEvents(t *testing.T) {
	for _, eventType := range []string{
		_FEISHU_EVENT_CREATED, _FEISHU_EVENT_UPDATED, _FEISHU_EVENT_DELETED,
	} {
		t.Run("[BR-21/AC-56] 可信事件 "+eventType+" 触发一次资格复核并记录事件", func(t *testing.T) {
			env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
				pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
			const eventID = "evt-trusted-1"
			plaintext := eventTestPlaintext(t, eventTestBaseEnvelope(eventType, eventID, eventTestUnion))
			request := eventTestEnvelope(t, plaintext)
			request.Header.Set("X-Trace-Id", "trace-event-1")
			result, err := env.service.HandleFeishuEvent(context.Background(), request)
			if err != nil {
				t.Fatalf("HandleFeishuEvent() error = %v; want nil", err)
			}
			if result.StatusCode != http.StatusOK || result.Duplicate {
				t.Errorf("StatusCode = %d, Duplicate = %v; want 200 且首次非重复",
					result.StatusCode, result.Duplicate)
			}
			eventTestAssertResultBody(t, "可信事件首次回执", result, 0, "success")
			if result.Outcome.Decision != QualificationDecisionApplied {
				t.Errorf("Outcome.Decision = %q; want %q",
					result.Outcome.Decision, QualificationDecisionApplied)
			}
			if result.Outcome.Account == nil || result.Outcome.Account.EvidenceVersion != 2 {
				t.Errorf("Outcome.Account = %+v; want 合并后证据版本 2", result.Outcome.Account)
			}
			account := env.account(eventTestUnion)
			if account == nil {
				t.Fatal("事件处理后账号缺失; want 保留账号")
			}
			if account.EvidenceVersion != 2 || account.LastVerifiedAt != eventTestNow().UnixMicro() {
				t.Errorf("账号 EvidenceVersion=%d LastVerifiedAt=%d; want 2 与 %d",
					account.EvidenceVersion, account.LastVerifiedAt, eventTestNow().UnixMicro())
			}
			if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
				t.Errorf("QualificationState = %v; want ACTIVE", account.QualificationState)
			}
			if env.directory.callCount() != 1 {
				t.Errorf("目录查询次数 = %d; want 1", env.directory.callCount())
			}
			events := env.events()
			if len(events) != 1 {
				t.Fatalf("事件记录数 = %d; want 1", len(events))
			}
			event := events[0]
			if event.TenantKey != eventTestTenant || event.Source != _FEISHU_EVENT_SOURCE ||
				event.EventId != eventID || event.SubjectUnionId != eventTestUnion {
				t.Errorf("事件记录主体 = %+v; want 租户、来源、事件 ID 与 union_id 一致", event)
			}
			if event.EventOccurredAt != 1765958400000*1000 {
				t.Errorf("EventOccurredAt = %d; want create_time 毫秒转换为微秒", event.EventOccurredAt)
			}
			if event.ProcessedAt != eventTestNow().UnixMicro() || event.TraceId != "trace-event-1" {
				t.Errorf("ProcessedAt=%d TraceId=%q; want 受控时钟与 trace",
					event.ProcessedAt, event.TraceId)
			}
			if event.Decision != string(QualificationDecisionApplied) ||
				event.DecisionReason != eventType || event.EvidenceVersion != 2 {
				t.Errorf("事件裁决 = (%q, %q, %d); want (applied, %s, 2)",
					event.Decision, event.DecisionReason, event.EvidenceVersion, eventType)
			}
			audits := env.audits()
			if len(audits) != 1 || audits[0].Action != _AUDIT_ACTION_ACTIVE_CONFIRMED ||
				audits[0].TraceId != "trace-event-1" {
				t.Errorf("审计 = %+v; want 一次主动确认且带 trace", audits)
			}

			// 同一事件重投：只确认，不再次查询或改变业务状态。
			beforeReplay := env.account(eventTestUnion)
			replayResult, replayErr := env.service.HandleFeishuEvent(context.Background(), eventTestEnvelope(t, plaintext))
			if replayErr != nil {
				t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", replayErr)
			}
			if replayResult.StatusCode != http.StatusOK || !replayResult.Duplicate {
				t.Errorf("重投 StatusCode=%d Duplicate=%v; want 200 且 Duplicate=true",
					replayResult.StatusCode, replayResult.Duplicate)
			}
			eventTestAssertResultBody(t, "可信事件重投回执", replayResult, 0, "success")
			if replayResult.Outcome.Decision != "" {
				t.Errorf("重投 Outcome.Decision = %q; want 空（未再次执行合并）", replayResult.Outcome.Decision)
			}
			if env.directory.callCount() != 1 || len(env.events()) != 1 || len(env.audits()) != 1 {
				t.Errorf("重投后副作用: directory=%d events=%d audits=%d; want 1/1/1",
					env.directory.callCount(), len(env.events()), len(env.audits()))
			}
			eventTestAssertAccountEqual(t, env.account(eventTestUnion), beforeReplay)
		})
	}
}

// Test_HandleFeishuEvent_AppliesQualificationEvidence 核对回调按既有资格归并处理未知与旧归属。
func Test_HandleFeishuEvent_AppliesQualificationEvidence(t *testing.T) {
	t.Run("[BR-06/AC-14] 归属未知的离职事件进入待归属并推进撤销代次", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		env.directory.setEvidence(eventTestEmploymentEvidence(
			eventTestUnion, EmploymentDeparted, TenureAttributionUnknown,
		))
		result, err := env.send(eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-pending", eventTestUnion),
		))
		if err != nil {
			t.Fatalf("HandleFeishuEvent() error = %v; want nil", err)
		}
		eventTestAssertResultBody(t, "未知归属事件回执", result, 0, "success")
		if result.Outcome.Decision != QualificationDecisionApplied ||
			!result.Outcome.StopLoss || !result.Outcome.RequiresReview {
			t.Errorf("Outcome = %+v; want applied、stop_loss、requires_review", result.Outcome)
		}
		account := env.account(eventTestUnion)
		if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING {
			t.Errorf("QualificationState = %v; want ATTRIBUTION_PENDING", account.QualificationState)
		}
		if account.AccountGeneration != 1 || account.EvidenceVersion != 2 {
			t.Errorf("AccountGeneration=%d EvidenceVersion=%d; want 1 与 2",
				account.AccountGeneration, account.EvidenceVersion)
		}
		audits := env.audits()
		if len(audits) != 1 || audits[0].Action != _AUDIT_ACTION_ATTRIBUTION_PENDING {
			t.Errorf("审计 = %+v; want 一次待归属审计", audits)
		}
	})
	t.Run("[BR-06/AC-13] 已证旧归属通知仅审计并保留当前在职", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.directory.setEvidence(eventTestEmploymentEvidence(
			eventTestUnion, EmploymentDeparted, TenureAttributionPrevious,
		))
		result, err := env.send(eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-old-notice", eventTestUnion),
		))
		if err != nil {
			t.Fatalf("HandleFeishuEvent() error = %v; want nil", err)
		}
		eventTestAssertResultBody(t, "旧归属通知回执", result, 0, "success")
		if result.Outcome.Decision != QualificationDecisionOldNoticeIgnored {
			t.Errorf("Outcome.Decision = %q; want %q",
				result.Outcome.Decision, QualificationDecisionOldNoticeIgnored)
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		audits := env.audits()
		if len(audits) != 1 || audits[0].Action != _AUDIT_ACTION_OLD_NOTICE_IGNORED {
			t.Errorf("审计 = %+v; want 一次旧通知审计", audits)
		}
		events := env.events()
		if len(events) != 1 || events[0].Decision != string(QualificationDecisionOldNoticeIgnored) {
			t.Errorf("事件记录 = %+v; want decision=old_notice_ignored", events)
		}
	})
}

// Test_HandleFeishuEvent_IgnoresUnknownTypeAndMissingUnion 核对未知类型与缺失主体只确认不改账号。
func Test_HandleFeishuEvent_IgnoresUnknownTypeAndMissingUnion(t *testing.T) {
	unknown := eventTestBaseEnvelope("contact.user.unknown_v1", "evt-unknown-type", eventTestUnion)
	emptyUnion := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-empty-union", "")
	missingUnion := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-missing-union", "")
	missingUnion["event"] = map[string]any{"object": map[string]any{}}
	missingObject := eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-missing-object", "")
	missingObject["event"] = map[string]any{}
	cases := []struct {
		name      string
		plaintext []byte
	}{
		{
			name:      "[BR-21/AC-56] 未知事件类型只确认不改变账号",
			plaintext: eventTestPlaintext(t, unknown),
		},
		{
			name:      "[BR-21/AC-56] 缺少 event.object 只确认不改变账号",
			plaintext: eventTestPlaintext(t, missingObject),
		},
		{
			name:      "[BR-21/AC-56] event.object 缺少 union_id 字段只确认不改变账号",
			plaintext: eventTestPlaintext(t, missingUnion),
		},
		{
			name:      "[BR-21/AC-56] union_id 为空只确认不改变账号",
			plaintext: eventTestPlaintext(t, emptyUnion),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
				pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
			before := env.account(eventTestUnion)
			result, err := env.send(tc.plaintext)
			if err != nil {
				t.Fatalf("HandleFeishuEvent() error = %v; want nil", err)
			}
			if result.StatusCode != http.StatusOK || result.Duplicate {
				t.Errorf("StatusCode=%d Duplicate=%v; want 200 且非重复",
					result.StatusCode, result.Duplicate)
			}
			eventTestAssertResultBody(t, "忽略事件回执", result, 0, "success")
			if result.Outcome.Decision != "" {
				t.Errorf("Outcome.Decision = %q; want 空（未执行复核）", result.Outcome.Decision)
			}
			if env.directory.callCount() != 0 {
				t.Errorf("目录查询次数 = %d; want 0", env.directory.callCount())
			}
			if len(env.events()) != 0 || len(env.audits()) != 0 {
				t.Errorf("事件记录=%d 审计=%d; want 0/0", len(env.events()), len(env.audits()))
			}
			if calls := env.db.callSnapshot(); len(calls) != 0 {
				t.Errorf("事务调用 = %v; want 0", calls)
			}
			eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		})
	}
}

// Test_HandleFeishuEvent_IdempotentConcurrentDelivery 核对并发重投时只产生一次业务效果。
func Test_HandleFeishuEvent_IdempotentConcurrentDelivery(t *testing.T) {
	t.Run("[BR-21/AC-56] 同一事件并发投递只落一次状态变化与事件记录", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-concurrent", eventTestUnion),
		)
		first := eventTestEnvelope(t, plaintext)
		second := eventTestEnvelope(t, plaintext)
		var arrived sync.WaitGroup
		arrived.Add(2)
		release := make(chan struct{})
		env.directory.setHook(func(context.Context, string, string) error {
			arrived.Done()
			<-release
			return nil
		})
		type outcome struct {
			result FeishuEventResult
			err    error
		}
		results := make(chan outcome, 2)
		for _, request := range []*http.Request{first, second} {
			go func(request *http.Request) {
				result, err := env.service.HandleFeishuEvent(context.Background(), request)
				results <- outcome{result: result, err: err}
			}(request)
		}
		arrivedDone := make(chan struct{})
		go func() {
			arrived.Wait()
			close(arrivedDone)
		}()
		select {
		case <-arrivedDone:
		case <-time.After(5 * time.Second):
			t.Fatal("等待两个并发查询到达屏障超时")
		}
		close(release)
		var received []outcome
		for index := 0; index < 2; index++ {
			received = append(received, <-results)
		}
		applied, duplicate := 0, 0
		for _, item := range received {
			if item.err != nil {
				t.Errorf("并发 HandleFeishuEvent() error = %v; want nil", item.err)
			}
			if item.result.StatusCode != http.StatusOK {
				t.Errorf("并发 StatusCode = %d; want 200", item.result.StatusCode)
			}
			eventTestAssertResultBody(t, "并发事件回执", item.result, 0, "success")
			if item.result.Duplicate {
				duplicate++
			} else if item.result.Outcome.Decision == QualificationDecisionApplied {
				applied++
			}
		}
		if applied != 1 || duplicate != 1 {
			t.Errorf("applied=%d duplicate=%d; want 1 与 1", applied, duplicate)
		}
		if env.directory.callCount() != 2 {
			t.Errorf("目录查询次数 = %d; want 2（两个请求都通过重复前置检查后并发）",
				env.directory.callCount())
		}
		account := env.account(eventTestUnion)
		if account.EvidenceVersion != 2 {
			t.Errorf("EvidenceVersion = %d; want 2（只推进一次）", account.EvidenceVersion)
		}
		if len(env.events()) != 1 {
			t.Errorf("事件记录数 = %d; want 1", len(env.events()))
		}
		if len(env.audits()) != 1 {
			t.Errorf("审计数 = %d; want 1", len(env.audits()))
		}
	})
}

// Test_HandleFeishuEvent_FailureDoesNotConsumeEvent 核对失败不提前写入事件，提交或审计失败语义正确。
func Test_HandleFeishuEvent_FailureDoesNotConsumeEvent(t *testing.T) {
	t.Run("[BR-21/AC-56] 目录查询失败不记录事件且可重投", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		lookupErr := errors.New("合成飞书不可用")
		env.directory.setError(lookupErr)
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-retry", eventTestUnion),
		)
		result, err := env.send(plaintext)
		if err == nil {
			t.Fatal("HandleFeishuEvent() error = nil; want 目录失败")
		}
		if !errors.Is(err, lookupErr) {
			t.Errorf("HandleFeishuEvent() error = %v; want 保留原始原因链", err)
		}
		directoryTestRequireUError(
			t, "目录查询失败", err,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "查询员工资格失败",
		)
		if result.StatusCode != http.StatusInternalServerError {
			t.Errorf("StatusCode = %d; want 500", result.StatusCode)
		}
		eventTestAssertResultBody(t, "目录查询失败回执", result, http.StatusInternalServerError, "飞书事件处理失败")
		if strings.Contains(string(result.Body), lookupErr.Error()) {
			t.Errorf("失败响应体 = %s; want 不泄漏内部原因", result.Body)
		}
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("目录失败后 events=%d audits=%d; want 0/0（不得提前吞事件）",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		env.directory.setError(nil)
		retryResult, retryErr := env.send(plaintext)
		if retryErr != nil {
			t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", retryErr)
		}
		eventTestAssertResultBody(t, "目录失败重投回执", retryResult, 0, "success")
		if retryResult.Duplicate || retryResult.Outcome.Decision != QualificationDecisionApplied {
			t.Errorf("重投结果 = %+v; want 非重复 applied", retryResult)
		}
		if account := env.account(eventTestUnion); account.EvidenceVersion != 2 {
			t.Errorf("重投后 EvidenceVersion = %d; want 2", account.EvidenceVersion)
		}
		if len(env.events()) != 1 || len(env.audits()) != 1 {
			t.Errorf("重投后 events=%d audits=%d; want 1/1", len(env.events()), len(env.audits()))
		}
	})
	t.Run("[BR-21/AC-56] 事件记录写入失败回滚资格更新并可重投", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.db.failInsertEventOnce = true
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-insert-fail", eventTestUnion),
		)
		result, err := env.send(plaintext)
		if err == nil {
			t.Fatal("HandleFeishuEvent() error = nil; want 事件写入失败")
		}
		if result.StatusCode != http.StatusInternalServerError {
			t.Errorf("StatusCode = %d; want 500", result.StatusCode)
		}
		eventTestAssertResultBody(t, "事件写入失败回执", result, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("事件写入失败后 events=%d audits=%d; want 0/0",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		retryResult, retryErr := env.send(plaintext)
		if retryErr != nil {
			t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", retryErr)
		}
		eventTestAssertResultBody(t, "事件写入失败重投回执", retryResult, 0, "success")
		if retryResult.Outcome.Decision != QualificationDecisionApplied {
			t.Errorf("重投 Outcome.Decision = %q; want applied", retryResult.Outcome.Decision)
		}
		if account := env.account(eventTestUnion); account.EvidenceVersion != 2 {
			t.Errorf("重投后 EvidenceVersion = %d; want 2", account.EvidenceVersion)
		}
		if len(env.events()) != 1 || len(env.audits()) != 1 {
			t.Errorf("重投后 events=%d audits=%d; want 1/1", len(env.events()), len(env.audits()))
		}
	})
	t.Run("[BR-21/AC-56] 资格落库失败不提前记录事件", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.db.failUpdateAccountOnce = true
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-update-fail", eventTestUnion),
		)
		updateResult, updateErr := env.send(plaintext)
		if updateErr == nil {
			t.Fatal("HandleFeishuEvent() error = nil; want 资格落库失败")
		}
		eventTestAssertResultBody(t, "资格落库失败回执", updateResult, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("资格落库失败后 events=%d audits=%d; want 0/0",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		retryResult, retryErr := env.send(plaintext)
		if retryErr != nil {
			t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", retryErr)
		}
		eventTestAssertResultBody(t, "资格落库失败重投回执", retryResult, 0, "success")
		if account := env.account(eventTestUnion); account.EvidenceVersion != 2 {
			t.Errorf("重投后 EvidenceVersion = %d; want 2", account.EvidenceVersion)
		}
		if len(env.events()) != 1 {
			t.Errorf("重投后事件记录数 = %d; want 1", len(env.events()))
		}
	})
	t.Run("[BR-21/AC-56] 提交失败视为结果未知且不提前写入事件", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.db.failCommitOnce = true
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-commit-fail", eventTestUnion),
		)
		data, err := env.send(plaintext)
		if err == nil {
			t.Fatal("HandleFeishuEvent() error = nil; want 提交失败")
		}
		if data.StatusCode != http.StatusInternalServerError {
			t.Errorf("StatusCode = %d; want 500", data.StatusCode)
		}
		eventTestAssertResultBody(t, "提交失败回执", data, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("提交失败后 events=%d audits=%d; want 0/0",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
		retryResult, retryErr := env.send(plaintext)
		if retryErr != nil {
			t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", retryErr)
		}
		eventTestAssertResultBody(t, "提交失败重投回执", retryResult, 0, "success")
		if account := env.account(eventTestUnion); account.EvidenceVersion != 2 {
			t.Errorf("重投后 EvidenceVersion = %d; want 2", account.EvidenceVersion)
		}
		if len(env.events()) != 1 {
			t.Errorf("重投后事件记录数 = %d; want 1", len(env.events()))
		}
	})
	t.Run("[BR-18/BR-21/AC-48] 审计失败不回滚已提交的资格状态与事件记录", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		env.db.auditErr = errors.New("合成审计不可用")
		plaintext := eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-audit-fail", eventTestUnion),
		)
		result, err := env.send(plaintext)
		if err != nil {
			t.Fatalf("HandleFeishuEvent() error = %v; want nil（自动止损不等审计）", err)
		}
		if result.StatusCode != http.StatusOK || result.Duplicate {
			t.Errorf("StatusCode=%d Duplicate=%v; want 200 且首次", result.StatusCode, result.Duplicate)
		}
		eventTestAssertResultBody(t, "审计失败回执", result, 0, "success")
		if result.Outcome.Decision != QualificationDecisionApplied ||
			result.Outcome.AuditRecorded || result.Outcome.AuditFailure == nil ||
			result.AuditFailure == nil {
			t.Errorf("Outcome = %+v; want applied 且报告 AuditFailure", result.Outcome)
		}
		account := env.account(eventTestUnion)
		if account.EvidenceVersion != 2 || account.LastVerifiedAt != eventTestNow().UnixMicro() {
			t.Errorf("审计失败后账号 EvidenceVersion=%d LastVerifiedAt=%d; want 2 与 %d",
				account.EvidenceVersion, account.LastVerifiedAt, eventTestNow().UnixMicro())
		}
		if len(env.events()) != 1 || len(env.audits()) != 0 {
			t.Errorf("审计失败后 events=%d audits=%d; want 1/0",
				len(env.events()), len(env.audits()))
		}
		beforeReplay := env.account(eventTestUnion)
		replayResult, replayErr := env.send(plaintext)
		if replayErr != nil {
			t.Fatalf("重投 HandleFeishuEvent() error = %v; want nil", replayErr)
		}
		if !replayResult.Duplicate {
			t.Errorf("重投 Duplicate = %v; want true（事件已提交，不再回退）", replayResult.Duplicate)
		}
		eventTestAssertResultBody(t, "审计失败重投回执", replayResult, 0, "success")
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), beforeReplay)
	})
	t.Run("[BR-21/AC-56] 目录证据主体错配不记录事件也不改账号", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.directory.setEvidence(eventTestActiveEvidence("on_other"))
		result, err := env.send(eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-subject-mismatch", eventTestUnion),
		))
		if err == nil {
			t.Fatal("HandleFeishuEvent() error = nil; want 主体错配拒绝")
		}
		directoryTestRequireUError(
			t, "目录证据主体错配", err,
			int32(pb.ErrorCode_INVALID_CREDENTIAL), "可信租户或员工主体不一致",
		)
		if result.StatusCode != http.StatusInternalServerError {
			t.Errorf("StatusCode = %d; want 500", result.StatusCode)
		}
		eventTestAssertResultBody(t, "主体错配失败回执", result, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("主体错配后 events=%d audits=%d; want 0/0",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
	})
	t.Run("[BR-07/AC-15] 已取消上下文不记录事件也不改账号", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		request := eventTestEnvelope(t, eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-canceled", eventTestUnion),
		))
		result, err := env.service.HandleFeishuEvent(ctx, request)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("HandleFeishuEvent() error = %v; want 包装 context.Canceled", err)
		}
		directoryTestRequireUError(
			t, "已取消事件", err,
			int32(pb.ErrorCode_INTERNAL), "开启租户事务失败",
		)
		eventTestAssertResultBody(t, "已取消事件回执", result, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 || env.directory.callCount() != 0 {
			t.Errorf("取消后 events=%d audits=%d directory=%d; want 0/0/0",
				len(env.events()), len(env.audits()), env.directory.callCount())
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
	})
	t.Run("[BR-07/AC-15] 员工级单次查询超时按内部失败返回且不记录事件", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		before := env.account(eventTestUnion)
		env.service.queryTimeout = 20 * time.Millisecond
		env.directory.setHook(func(ctx context.Context, _, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		})
		result, err := env.send(eventTestPlaintext(
			t,
			eventTestBaseEnvelope(_FEISHU_EVENT_UPDATED, "evt-timeout", eventTestUnion),
		))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("HandleFeishuEvent() error = %v; want 包装 context.DeadlineExceeded", err)
		}
		directoryTestRequireUError(
			t, "员工级查询超时", err,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "查询员工资格失败",
		)
		if result.StatusCode != http.StatusInternalServerError {
			t.Errorf("StatusCode = %d; want 500", result.StatusCode)
		}
		eventTestAssertResultBody(t, "员工级查询超时回执", result, http.StatusInternalServerError, "飞书事件处理失败")
		if len(env.events()) != 0 || len(env.audits()) != 0 {
			t.Errorf("超时后 events=%d audits=%d; want 0/0",
				len(env.events()), len(env.audits()))
		}
		eventTestAssertAccountEqual(t, env.account(eventTestUnion), before)
	})
}

// Test_HandleFeishuEvent_NewServiceValidation 核对构造器拒绝缺失凭据或依赖。
func Test_HandleFeishuEvent_NewServiceValidation(t *testing.T) {
	env := newEventTestEnv(t)
	valid := FeishuEventServiceOptions{
		Feishu:        FeishuOptions{TenantKey: eventTestTenant, AppID: eventTestAppID},
		Secrets:       FeishuSecrets{VerificationToken: eventTestVerificationToken, EncryptKey: eventTestEncryptKey},
		Qualification: env.qualification,
		Directory:     env.directory,
	}
	if _, err := NewFeishuEventService(valid); err != nil {
		t.Fatalf("有效 NewFeishuEventService() error = %v; want nil", err)
	}
	cases := []struct {
		name   string
		mutate func(*FeishuEventServiceOptions)
		want   string
	}{
		{
			name:   "[BR-21] 缺少资格入口拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) { options.Qualification = nil },
			want:   "资格合并服务未配置",
		},
		{
			name:   "[BR-21] 缺少目录端口拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) { options.Directory = nil },
			want:   "通讯录查询端口未配置",
		},
		{
			name:   "[BR-21] 缺少租户拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) { options.Feishu.TenantKey = "" },
			want:   "tenant_key 未归一化或为空",
		},
		{
			name: "[BR-21] 租户未归一化拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) {
				options.Feishu.TenantKey = " tenant_event "
			},
			want: "tenant_key 未归一化或为空",
		},
		{
			name:   "[BR-21] 缺少应用 ID 拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) { options.Feishu.AppID = " " },
			want:   "app_id 未归一化或为空",
		},
		{
			name: "[BR-21] 缺少 verification token 拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) {
				options.Secrets.VerificationToken = ""
			},
			want: "Verification Token 未配置",
		},
		{
			name: "[BR-21] 缺少 encrypt key 拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) {
				options.Secrets.EncryptKey = ""
			},
			want: "Encrypt Key 未配置",
		},
		{
			name: "[BR-21] 负查询超时拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) {
				options.QueryTimeout = -time.Second
			},
			want: "查询超时不能为负数",
		},
		{
			name: "[BR-21] 负请求体上限拒绝构造",
			mutate: func(options *FeishuEventServiceOptions) {
				options.MaxBodyBytes = -1
			},
			want: "请求体上限不能为负数",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := valid
			tc.mutate(&options)
			service, err := NewFeishuEventService(options)
			if service != nil {
				t.Errorf("拒绝构造返回 service = %+v; want nil", service)
			}
			directoryTestRequireUError(
				t, tc.name, err, int32(pb.ErrorCode_INTERNAL), tc.want,
			)
		})
	}
}

// Test_HandleFeishuEvent_EventRecordSQLitePersistence 验证 SQL 适配层上的事件去重往返与唯一键冲突。
func Test_HandleFeishuEvent_EventRecordSQLitePersistence(t *testing.T) {
	t.Run("[BR-21/AC-56] 事件去重记录在进程内 SQLite 上可插入、读回并被唯一键拒绝重复", func(t *testing.T) {
		now := eventTestNow()
		store, pool := openStoreTestSQLiteAdminStore(t, now)
		client := pool.Get("store-test")
		if client == nil || client.DB() == nil {
			t.Fatal("SQLite 测试库客户端未就绪")
		}
		if err := client.DB().Exec(`CREATE TABLE admin_events (
			id CHAR(32) NOT NULL PRIMARY KEY,
			tenant_key VARCHAR(128) NOT NULL,
			source VARCHAR(64) NOT NULL,
			event_id VARCHAR(128) NOT NULL,
			subject_union_id VARCHAR(128) NOT NULL DEFAULT '',
			event_occurred_at DATETIME(6) NOT NULL,
			decision VARCHAR(64) NOT NULL,
			decision_reason VARCHAR(255) NOT NULL DEFAULT '',
			evidence_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
			processed_at DATETIME(6) NOT NULL,
			trace_id VARCHAR(128) NOT NULL DEFAULT '',
			UNIQUE (tenant_key, source, event_id)
		)`).Error; err != nil {
			t.Fatalf("创建 SQLite 事件表失败: %v", err)
		}
		event := &pb.AdminEventModel{
			Id:              "000000000000000000000000000000b1",
			TenantKey:       eventTestTenant,
			Source:          _FEISHU_EVENT_SOURCE,
			EventId:         "evt-sqlite",
			SubjectUnionId:  eventTestUnion,
			EventOccurredAt: now.Add(-time.Second).UnixMicro(),
			Decision:        string(QualificationDecisionApplied),
			DecisionReason:  _FEISHU_EVENT_UPDATED,
			EvidenceVersion: 2,
			ProcessedAt:     now.UnixMicro(),
			TraceId:         "trace-sqlite",
		}
		var found *pb.AdminEventModel
		err := store.withTenantTx(context.Background(), eventTestTenant, func(
			ctx context.Context,
			tx *tenantTx,
		) error {
			eventStore, err := feishuEventStore(tx)
			if err != nil {
				return err
			}
			missing, err := eventStore.FindFeishuEvent(
				ctx, eventTestTenant, _FEISHU_EVENT_SOURCE, event.EventId,
			)
			if err != nil {
				return err
			}
			if missing != nil {
				t.Errorf("插入前 FindFeishuEvent() = %+v; want nil", missing)
			}
			if err := eventStore.InsertFeishuEvent(ctx, event); err != nil {
				return err
			}
			found, err = eventStore.FindFeishuEvent(
				ctx, eventTestTenant, _FEISHU_EVENT_SOURCE, event.EventId,
			)
			return err
		})
		if err != nil {
			t.Fatalf("插入事件记录事务 error = %v; want nil", err)
		}
		if !proto.Equal(found, event) {
			t.Errorf("事件记录往返 = %+v; want %+v", found, event)
		}
		duplicateErr := store.withTenantTx(context.Background(), eventTestTenant, func(
			ctx context.Context,
			tx *tenantTx,
		) error {
			eventStore, err := feishuEventStore(tx)
			if err != nil {
				return err
			}
			return eventStore.InsertFeishuEvent(ctx, event)
		})
		if duplicateErr == nil {
			t.Error("重复插入 error = nil; want 唯一键冲突")
		}
		var count int64
		if err := client.DB().Table(_TABLE_EVENTS).Count(&count).Error; err != nil {
			t.Fatalf("统计事件记录失败: %v", err)
		}
		if count != 1 {
			t.Errorf("事件记录数 = %d; want 1（唯一键拒绝重复）", count)
		}
	})
}
