package admin

// 本文件实现在职与超管资格的持续复核：按有效会话和待归属索引生成复核候选，
// 以持久化工作项租约分批认领员工，在租户外调用通讯录并以依据版本合并证据。
// 复核只复用资格合并的权威状态写入；批次预算、查询超时与重试都由注入参数约束，
// 不提供 Q-10 未冻结的生产默认值。租约过期可被其他实例接管，过时证据不会覆盖新判定。

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"gorm.io/gorm/clause"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_TABLE_REVIEW_WORK_ITEMS    = "admin_review_work_items"
	_REVIEW_LEASE_SEPARATOR     = "#"
	_REVIEW_MAX_INSTANCE_ID     = 96
	_REVIEW_REASON_SESSION      = pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION
	_REVIEW_REASON_PENDING      = pb.AdminReviewReason_ADMIN_REVIEW_REASON_PENDING_ATTRIBUTION
	_REVIEW_STATUS_PENDING_TEXT = "pending"
	_REVIEW_MAX_DURATION        = time.Duration(1<<63 - 1)
)

// errReviewBudgetExhausted 表示最坏队列估算或运行期硬截止已无法保证 15 分钟结果上限。
var errReviewBudgetExhausted = errors.New("复核总预算不足以覆盖最坏队列耗时")

// ReviewConfig 保存持续复核所需的注入参数；Q-10 未冻结生产数值，零值不补默认。
type ReviewConfig struct {
	TenantKey         string        // 复核所属可信租户
	InstanceID        string        // 实例稳定标识，作为租约持有者前缀
	LeaseDuration     time.Duration // 租约有效期，必须长于单批总预算
	DueAfter          time.Duration // 距最近成功核验多久后再次复核，必须大于 0
	PersistenceBudget time.Duration // 每员工资格合并、工作项收尾与批次认领的锁等待/落库预留
	Options           ReviewOptions // 批次、查询、重试与整轮总预算参数
}

// validate 校验注入的复核参数，并把整轮队列、批次、查询重试与持久化预留统一纳入最坏耗时。
func (c ReviewConfig) validate() error {
	if strings.TrimSpace(c.TenantKey) == "" {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: tenant_key 不能为空")
	}
	if c.TenantKey != strings.TrimSpace(c.TenantKey) {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: tenant_key 含首尾空白")
	}
	if err := validateReviewInstanceID(c.InstanceID); err != nil {
		return err
	}
	if err := c.Options.validate(); err != nil {
		return err
	}
	if c.LeaseDuration <= 0 {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: lease_duration 必须大于 0")
	}
	if c.DueAfter <= 0 {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: due_after 必须大于 0")
	}
	if c.PersistenceBudget <= 0 {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: persistence_budget 必须大于 0")
	}
	if c.LeaseDuration <= c.Options.BatchTimeout {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: 租约有效期必须长于单批总预算")
	}
	if reviewBatchWorst(c) > c.Options.BatchTimeout {
		return uerror.New(
			pb.ErrorCode_INTERNAL,
			"复核配置无效: 单个满批的最坏耗时（逐员工查询重试、落库预留与批次认领）超过 batch_timeout",
		)
	}
	// 员工到期后还需覆盖一次租约接管窗口，以及覆盖全部到期队列的一整轮 Budget。
	window := reviewSaturatingAdd(
		reviewSaturatingAdd(c.DueAfter, c.LeaseDuration), c.Options.Budget,
	)
	if window > _MAX_REVIEW_BUDGET {
		return uerror.New(
			pb.ErrorCode_INTERNAL,
			"复核配置无效: 复核到期、租约接管与整轮总预算之和不得超过 15 分钟",
		)
	}
	return nil
}

// reviewQueryWorst 是单个员工最多 (RetryLimit+1) 次查询与重试等待的最坏耗时。
func reviewQueryWorst(options ReviewOptions) time.Duration {
	attempts := reviewSaturatingMul(options.QueryTimeout, options.RetryLimit+1)
	return reviewSaturatingAdd(attempts, reviewSaturatingMul(options.RetryInterval, options.RetryLimit))
}

// reviewEmployeeWorst 是单个员工查询重试加资格合并与工作项收尾两次持久化预留的最坏耗时。
func reviewEmployeeWorst(config ReviewConfig) time.Duration {
	return reviewSaturatingAdd(
		reviewQueryWorst(config.Options),
		reviewSaturatingMul(config.PersistenceBudget, 2),
	)
}

// reviewBatchWorst 是一个满批的最坏耗时，含批次认领事务的持久化与锁等待预留。
func reviewBatchWorst(config ReviewConfig) time.Duration {
	return reviewSaturatingAdd(
		reviewSaturatingMul(reviewEmployeeWorst(config), config.Options.BatchSize),
		config.PersistenceBudget,
	)
}

// reviewQueueWorst 是按串行批次处理 count 名到期员工的最坏队列耗时；
// 多实例通过租约分担员工，但单实例仍须以覆盖全部到期队列的串行上界校验 Budget。
func reviewQueueWorst(config ReviewConfig, count int) time.Duration {
	if count <= 0 {
		return 0
	}
	batches := (count + config.Options.BatchSize - 1) / config.Options.BatchSize
	return reviewSaturatingMul(reviewBatchWorst(config), batches)
}

// reviewSaturatingAdd 防止极大注入参数相加溢出，溢出时返回最大时长以便被上限校验拒绝。
func reviewSaturatingAdd(left, right time.Duration) time.Duration {
	if left < 0 || right < 0 {
		return _REVIEW_MAX_DURATION
	}
	if left > _REVIEW_MAX_DURATION-right {
		return _REVIEW_MAX_DURATION
	}
	return left + right
}

// reviewSaturatingMul 防止极大注入参数相乘溢出，溢出时返回最大时长以便被上限校验拒绝。
func reviewSaturatingMul(value time.Duration, count int) time.Duration {
	if value <= 0 || count <= 0 {
		return 0
	}
	if count > int(_REVIEW_MAX_DURATION/value) {
		return _REVIEW_MAX_DURATION
	}
	return value * time.Duration(count)
}

// validateReviewInstanceID 只接受有界、无控制字符的实例标识，避免租约持有者超过列长度。
func validateReviewInstanceID(value string) error {
	if value == "" || value != strings.TrimSpace(value) || !utf8.ValidString(value) {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: instance_id 必须为非空、首尾无空白的 UTF-8 值")
	}
	if strings.ContainsAny(value, "\x00\r\n\t") {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: instance_id 不能包含控制字符")
	}
	if utf8.RuneCountInString(value) > _REVIEW_MAX_INSTANCE_ID {
		return uerror.New(pb.ErrorCode_INTERNAL, "复核配置无效: instance_id 过长")
	}
	return nil
}

// ReviewItemStatus 是单个员工一次复核尝试的处理状态。
type ReviewItemStatus string

const (
	// ReviewItemPending 表示员工已被认领但尚未完成处理。
	ReviewItemPending ReviewItemStatus = _REVIEW_STATUS_PENDING_TEXT
	// ReviewItemApplied 表示复核证据已使权威资格状态或关系发生变化。
	ReviewItemApplied ReviewItemStatus = "applied"
	// ReviewItemUnchanged 表示复核证据有效但当前权威事实无需变化。
	ReviewItemUnchanged ReviewItemStatus = "unchanged"
	// ReviewItemStale 表示复核依据版本已被新事实取代，本次证据未覆盖新判定。
	ReviewItemStale ReviewItemStatus = "stale"
	// ReviewItemFailed 表示该员工在预算内查询或资格合并失败，工作项继续保留。
	ReviewItemFailed ReviewItemStatus = "failed"
	// ReviewItemSkipped 表示该员工因取消、总预算耗尽/硬截止或租约失效未完成本次复核。
	ReviewItemSkipped ReviewItemStatus = "skipped"
)

// ReviewItemResult 是单个员工一次复核尝试可观察的返回值。
type ReviewItemResult struct {
	UnionID         string                 // 员工 union_id
	Reasons         []pb.AdminReviewReason // 本次认领覆盖的复核原因
	Status          ReviewItemStatus       // 本次处理状态
	Attempts        int                    // 本次批次内实际发起的目录查询次数
	Outcome         QualificationOutcome   // 资格合并结果；未执行合并时为零值
	Err             error                  // 查询、合并失败或预算/取消原因；失败语义以 Status 为准
	CleanupErr      error                  // 权威合并已提交后的收尾失败，租约到期后由后续批次接管
	BudgetExhausted bool                   // 是否因整轮总预算耗尽被跳过（仅 Status=skipped 时为 true）
	FinishedAt      time.Time              // 完成查询、合并或放弃处理的受控时间
}

// ReviewBatchResult 是一次 RecheckBatch 调用覆盖整轮到期队列的结果；条目级失败不丢弃其他员工。
type ReviewBatchResult struct {
	StartedAt       time.Time          // 整轮复核开始计时的受控时间
	Deadline        time.Time          // 整轮总预算截止时间
	Claimed         int                // 整轮认领的员工数（按员工去重）
	Processed       int                // 整轮完成处理（成功或失败）的员工数
	Applied         int                // 证据已改变权威状态的员工数
	Unchanged       int                // 证据有效但无需变化的员工数
	Stale           int                // 依据版本被取代而未覆盖新判定的员工数
	Failed          int                // 查询或合并失败的员工数
	Skipped         int                // 因取消、预算或租约失效未完成处理的员工数
	Backlogged      int                // 停止时仍未认领的到期员工数
	BudgetExhausted bool               // 整轮是否触及总预算硬截止或最坏队列拒绝
	Items           []ReviewItemResult // 按认领顺序排列的逐员工结果
}

// IReviewWorkStore 是复核工作项与持久化租约的读写原语；由 admin 权威事务实现。
type IReviewWorkStore interface {
	// ListReviewWorkItems 在当前事务内读取租户的复核工作项。
	ListReviewWorkItems(ctx context.Context, tenantKey string) ([]*pb.AdminReviewWorkItemModel, error)
	// SaveReviewWorkItem 按（租户、员工、原因）插入或更新工作项与租约。
	SaveReviewWorkItem(ctx context.Context, item *pb.AdminReviewWorkItemModel) error
	// DeleteReviewWorkItem 删除不再进入复核集合的工作项。
	DeleteReviewWorkItem(ctx context.Context, tenantKey, unionID string, reason pb.AdminReviewReason) error
}

// ReviewService 编排按员工去重的持续复核批次；目录查询在租户外执行。
type ReviewService struct {
	store         *adminStore                                // 权威租户事务入口
	qualification *QualificationService                      // 复用资格证据的权威合并用例
	directory     IDirectory                                 // 模块定义的通讯录使用方接口
	config        ReviewConfig                               // 注入的批次、租约与到期参数
	leaseSequence atomic.Uint64                              // 进程内租约序号，保证同实例并发批次持有者不同
	sleep         func(context.Context, time.Duration) error // 可注入的重试等待
}

// newReviewService 校验依赖和参数后创建复核服务；缺失配置时拒绝构造而不给生产默认值。
func newReviewService(
	store *adminStore,
	qualification *QualificationService,
	directory IDirectory,
	config ReviewConfig,
) (*ReviewService, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核服务失败: 权威事务入口未配置")
	}
	if qualification == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核服务失败: 资格合并用例未配置")
	}
	if qualification.store != store {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核服务失败: 资格合并必须共享同一权威事务入口")
	}
	if directory == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核服务失败: 通讯录端口未配置")
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &ReviewService{
		store:         store,
		qualification: qualification,
		directory:     directory,
		config:        config,
		sleep:         reviewSleep,
	}, nil
}

// reviewSleep 在重试间隔内等待，同时响应取消。
func reviewSleep(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ready 检查零值服务，避免在调用入口解引用未配置依赖。
func (s *ReviewService) ready() error {
	if s == nil || s.store == nil || s.qualification == nil || s.directory == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "执行复核失败: 复核服务未完整配置")
	}
	return nil
}

// nextLeaseOwner 返回带实例前缀和进程内序号的租约持有者标识，用于阻止旧批次误清新租约。
func (s *ReviewService) nextLeaseOwner() string {
	sequence := s.leaseSequence.Add(1)
	return s.config.InstanceID + _REVIEW_LEASE_SEPARATOR + strconv.FormatUint(sequence, 10)
}

// reviewWindowBudget 返回复核到期、租约接管与整轮总预算构成的最坏结果时延。
func (s *ReviewService) reviewWindowBudget() time.Duration {
	return reviewSaturatingAdd(
		reviewSaturatingAdd(s.config.DueAfter, s.config.LeaseDuration),
		s.config.Options.Budget,
	)
}

// reviewEmployeeWorst 返回当前配置下单个员工的最坏处理耗时。
func (s *ReviewService) reviewEmployeeWorst() time.Duration {
	return reviewEmployeeWorst(s.config)
}

// reviewCandidate 是从权威快照推导出的待复核员工，按 union_id 唯一。
type reviewCandidate struct {
	unionID         string
	accountID       string
	evidenceVersion uint64
	lastVerifiedAt  int64
	session         bool
	pending         bool
}

// reasons 返回该员工当前应持有的复核原因，顺序固定以便断言与持久化。
func (c *reviewCandidate) reasons() []pb.AdminReviewReason {
	reasons := make([]pb.AdminReviewReason, 0, 2)
	if c.session {
		reasons = append(reasons, _REVIEW_REASON_SESSION)
	}
	if c.pending {
		reasons = append(reasons, _REVIEW_REASON_PENDING)
	}
	return reasons
}

// reviewClaimedEmployee 是本批已取得租约的员工及采集依据版本。
type reviewClaimedEmployee struct {
	unionID         string
	accountID       string
	evidenceVersion uint64
	reasons         []pb.AdminReviewReason
}

// reviewClaim 是一次已提交的批次认领计划，只在当前 RecheckBatch 调用内使用。
type reviewClaim struct {
	token          string
	startedAt      time.Time
	deadline       time.Time
	leaseExpiresAt time.Time
	employees      []reviewClaimedEmployee
	backlogged     int
}

// RecheckBatch 在 ReviewOptions.Budget 的整轮总预算内，连续认领并处理全部到期队列；
// 每个内部批次最多 BatchSize 名员工并受 BatchTimeout 截止约束。最坏队列估算超过剩余
// 总预算时在认领前拒绝，运行期越过预算硬截止则停止后续员工并返回 errReviewBudgetExhausted。
func (s *ReviewService) RecheckBatch(ctx context.Context) (ReviewBatchResult, error) {
	ctx = nonNilContext(ctx)
	if err := s.ready(); err != nil {
		return ReviewBatchResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ReviewBatchResult{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "执行复核批次失败: %w", err)
	}
	start := s.store.readTime()
	deadline := start.Add(s.config.Options.Budget)
	result := ReviewBatchResult{StartedAt: start, Deadline: deadline}
	token := s.nextLeaseOwner()
	attempted := make(map[string]struct{})
	for {
		if err := ctx.Err(); err != nil {
			finalizeReviewBatchResult(&result)
			return result, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核已取消: %w", err)
		}
		if !s.store.readTime().Before(deadline) {
			result.BudgetExhausted = true
			finalizeReviewBatchResult(&result)
			return result, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核整轮总预算已耗尽: %w", errReviewBudgetExhausted)
		}
		claim, err := s.claimReviewBatch(ctx, token, deadline, attempted)
		if err != nil {
			if errors.Is(err, errReviewBudgetExhausted) {
				result.BudgetExhausted = true
			}
			finalizeReviewBatchResult(&result)
			return result, err
		}
		if len(claim.employees) == 0 {
			result.Backlogged = claim.backlogged
			break
		}
		batchResult := newReviewBatchResult(claim)
		for _, employee := range claim.employees {
			attempted[employee.unionID] = struct{}{}
		}
		stop, stopErr := s.runReviewClaim(ctx, claim, &batchResult)
		mergeReviewBatchResult(&result, &batchResult)
		result.Backlogged = claim.backlogged
		if stop {
			cleanupErr := s.releaseReviewLeases(context.WithoutCancel(ctx), token, nil)
			if stopErr == nil {
				stopErr = cleanupErr
			} else if cleanupErr != nil {
				stopErr = errors.Join(stopErr, cleanupErr)
			}
			if errors.Is(stopErr, errReviewBudgetExhausted) {
				result.BudgetExhausted = true
			}
			finalizeReviewBatchResult(&result)
			return result, stopErr
		}
		if claim.backlogged == 0 {
			break
		}
	}
	finalizeReviewBatchResult(&result)
	return result, nil
}

// mergeReviewBatchResult 把内部批次的条目并入整轮结果；计数由 finalize 统一汇总。
func mergeReviewBatchResult(total, part *ReviewBatchResult) {
	total.Items = append(total.Items, part.Items...)
	if part.BudgetExhausted {
		total.BudgetExhausted = true
	}
}

// newReviewBatchResult 按认领计划初始化待处理条目，保证取消时也能看到未完成员工。
func newReviewBatchResult(claim *reviewClaim) ReviewBatchResult {
	items := make([]ReviewItemResult, len(claim.employees))
	for index, employee := range claim.employees {
		items[index] = ReviewItemResult{
			UnionID: employee.unionID,
			Reasons: append([]pb.AdminReviewReason(nil), employee.reasons...),
			Status:  ReviewItemPending,
		}
	}
	return ReviewBatchResult{
		StartedAt:  claim.startedAt,
		Deadline:   claim.deadline,
		Claimed:    len(claim.employees),
		Backlogged: claim.backlogged,
		Items:      items,
	}
}

// runReviewClaim 顺序处理本批员工；返回 true 时调用方需释放本批残留租约。
// 每个员工开始前都重验总/批次预算与最坏耗时，超预算后不再给后续员工放行或延后撤权。
func (s *ReviewService) runReviewClaim(
	ctx context.Context,
	claim *reviewClaim,
	result *ReviewBatchResult,
) (bool, error) {
	for index := range claim.employees {
		if err := ctx.Err(); err != nil {
			markReviewItemsSkipped(result, index)
			return true, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核批次已取消: %w", err)
		}
		now := s.store.readTime()
		if !now.Before(claim.deadline) {
			result.BudgetExhausted = true
			markReviewItemsBudgetSkipped(result, index)
			return true, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核预算截止已到: %w", errReviewBudgetExhausted)
		}
		if !now.Before(claim.leaseExpiresAt) {
			markReviewItemsSkipped(result, index)
			return true, nil
		}
		if claim.deadline.Sub(now) < s.reviewEmployeeWorst() {
			result.BudgetExhausted = true
			markReviewItemsBudgetSkipped(result, index)
			return true, uerror.Errorf(
				pb.ErrorCode_INTERNAL, "复核剩余预算不足以覆盖下一员工最坏耗时: %w", errReviewBudgetExhausted,
			)
		}
		item := s.recheckEmployee(ctx, claim, &claim.employees[index])
		result.Items[index] = item
		if item.BudgetExhausted {
			result.BudgetExhausted = true
			markReviewItemsBudgetSkipped(result, index+1)
			return true, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核员工预算已耗尽: %w", errReviewBudgetExhausted)
		}
		if err := ctx.Err(); err != nil {
			markReviewItemsSkipped(result, index+1)
			return true, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核批次已取消: %w", err)
		}
		if !s.store.readTime().Before(claim.deadline) {
			result.BudgetExhausted = true
			markReviewItemsBudgetSkipped(result, index+1)
			return true, uerror.Errorf(pb.ErrorCode_INTERNAL, "复核落库后已越过预算截止: %w", errReviewBudgetExhausted)
		}
	}
	return false, nil
}

// markReviewItemsSkipped 把尚未处理的认领条目标记为跳过。
func markReviewItemsSkipped(result *ReviewBatchResult, from int) {
	for index := from; index < len(result.Items); index++ {
		if result.Items[index].Status == ReviewItemPending {
			result.Items[index].Status = ReviewItemSkipped
		}
	}
}

// markReviewItemsBudgetSkipped 把因总预算截止未处理的条目标记为 Skipped 并注明预算原因。
func markReviewItemsBudgetSkipped(result *ReviewBatchResult, from int) {
	for index := from; index < len(result.Items); index++ {
		if result.Items[index].Status != ReviewItemPending {
			continue
		}
		result.Items[index].Status = ReviewItemSkipped
		result.Items[index].BudgetExhausted = true
		if result.Items[index].Err == nil {
			result.Items[index].Err = errReviewBudgetExhausted
		}
	}
}

// finalizeReviewBatchResult 根据条目状态汇总批次计数，避免多处维护计数不一致。
func finalizeReviewBatchResult(result *ReviewBatchResult) {
	result.Claimed = len(result.Items)
	result.Processed = 0
	result.Applied = 0
	result.Unchanged = 0
	result.Stale = 0
	result.Failed = 0
	result.Skipped = 0
	for _, item := range result.Items {
		switch item.Status {
		case ReviewItemApplied:
			result.Applied++
			result.Processed++
		case ReviewItemUnchanged:
			result.Unchanged++
			result.Processed++
		case ReviewItemStale:
			result.Stale++
			result.Processed++
		case ReviewItemFailed:
			result.Failed++
			result.Processed++
		case ReviewItemSkipped:
			result.Skipped++
		}
	}
}

// recheckEmployee 在批次预算内查询一名员工并按认领时的依据版本合并资格证据。
// 预算耗尽统一记为 Skipped + BudgetExhausted，预算内的查询/合并失败记为 Failed。
func (s *ReviewService) recheckEmployee(
	ctx context.Context,
	claim *reviewClaim,
	employee *reviewClaimedEmployee,
) ReviewItemResult {
	item := ReviewItemResult{
		UnionID: employee.unionID,
		Reasons: append([]pb.AdminReviewReason(nil), employee.reasons...),
		Status:  ReviewItemPending,
	}
	evidence, attempts, exhausted, err := s.fetchEmployeeEvidence(
		ctx, employee.unionID, claim.deadline,
	)
	item.Attempts = attempts
	item.BudgetExhausted = exhausted
	item.FinishedAt = s.store.readTime()
	if err != nil {
		item.Status = ReviewItemFailed
		if exhausted {
			item.Status = ReviewItemSkipped
		}
		item.Err = err
		item.CleanupErr = s.releaseReviewLeases(
			context.WithoutCancel(ctx), claim.token, []string{employee.unionID},
		)
		return item
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		item.Status = ReviewItemSkipped
		item.Err = ctxErr
		item.CleanupErr = s.releaseReviewLeases(
			context.WithoutCancel(ctx), claim.token, []string{employee.unionID},
		)
		return item
	}
	// 查询期间租约已到期时不再写入，避免旧批次在新持有者接管后提交过时证据。
	if !s.store.readTime().Before(claim.leaseExpiresAt) {
		item.Status = ReviewItemSkipped
		return item
	}
	now := s.store.readTime()
	remaining := claim.deadline.Sub(now)
	if remaining <= 0 || remaining < reviewSaturatingMul(s.config.PersistenceBudget, 2) {
		item.Status = ReviewItemSkipped
		item.BudgetExhausted = true
		item.Err = errReviewBudgetExhausted
		item.CleanupErr = s.releaseReviewLeases(
			context.WithoutCancel(ctx), claim.token, []string{employee.unionID},
		)
		return item
	}
	observation := QualificationObservation{
		TenantKey:    s.config.TenantKey,
		UnionID:      employee.unionID,
		BasisVersion: employee.evidenceVersion,
		Evidence:     evidence,
	}
	applyCtx, cancelApply := context.WithTimeout(ctx, remaining)
	outcome, applyErr := s.qualification.ApplyQualification(applyCtx, observation)
	cancelApply()
	item.Outcome = outcome
	if applyErr != nil {
		item.Status = ReviewItemFailed
		item.Err = applyErr
		if ctxErr := ctx.Err(); ctxErr != nil {
			item.Status = ReviewItemSkipped
			item.Err = ctxErr
		}
		item.FinishedAt = s.store.readTime()
		if !item.FinishedAt.Before(claim.deadline) {
			item.Status = ReviewItemSkipped
			item.BudgetExhausted = true
		}
		item.CleanupErr = s.releaseReviewLeases(
			context.WithoutCancel(ctx), claim.token, []string{employee.unionID},
		)
		return item
	}
	item.Status = reviewItemStatusFromOutcome(outcome)
	item.FinishedAt = s.store.readTime()
	cleanupRemaining := claim.deadline.Sub(item.FinishedAt)
	if cleanupRemaining <= 0 {
		item.CleanupErr = errReviewBudgetExhausted
		return item
	}
	reconcileCtx, cancelReconcile := context.WithTimeout(
		context.WithoutCancel(ctx), cleanupRemaining,
	)
	item.CleanupErr = s.reconcileReviewedEmployee(reconcileCtx, claim.token, employee.unionID)
	cancelReconcile()
	return item
}

// reviewItemStatusFromOutcome 把资格合并结论映射为复核条目状态。
func reviewItemStatusFromOutcome(outcome QualificationOutcome) ReviewItemStatus {
	switch outcome.Decision {
	case QualificationDecisionApplied:
		return ReviewItemApplied
	case QualificationDecisionStale:
		return ReviewItemStale
	default:
		return ReviewItemUnchanged
	}
}

// fetchEmployeeEvidence 在批次预算内按查询超时和重试上限取得一份可用证据。
// 返回的 budgetExhausted 表示查询或重试等待已耗尽批次预算，调用方不得继续下一员工。
func (s *ReviewService) fetchEmployeeEvidence(
	ctx context.Context,
	unionID string,
	deadline time.Time,
) (DirectoryEvidence, int, bool, error) {
	attempts := 0
	options := s.config.Options
	for attempt := 0; attempt <= options.RetryLimit; attempt++ {
		if err := ctx.Err(); err != nil {
			return DirectoryEvidence{}, attempts, false, err
		}
		now := s.store.readTime()
		if !now.Before(deadline) {
			return DirectoryEvidence{}, attempts, true, context.DeadlineExceeded
		}
		remaining := deadline.Sub(now)
		queryBudget := options.QueryTimeout
		if remaining < queryBudget {
			queryBudget = remaining
		}
		attemptDeadline := now.Add(queryBudget)
		queryCtx, cancel := context.WithTimeout(ctx, queryBudget)
		evidence, err := s.directory.LookupEmployee(queryCtx, s.config.TenantKey, unionID)
		cancel()
		attempts++
		finishedAt := s.store.readTime()
		if err == nil && !finishedAt.Before(attemptDeadline) {
			// 超出单次查询预算后才返回的证据不可采用，防止把超时结果写成新判定。
			err = context.DeadlineExceeded
		}
		if err == nil && !finishedAt.Before(deadline) {
			err = context.DeadlineExceeded
		}
		if err == nil {
			return evidence, attempts, false, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return DirectoryEvidence{}, attempts, false, ctxErr
		}
		if !finishedAt.Before(deadline) {
			return DirectoryEvidence{}, attempts, true, err
		}
		if attempt == options.RetryLimit {
			return DirectoryEvidence{}, attempts, false, err
		}
		if options.RetryInterval > 0 {
			if !finishedAt.Add(options.RetryInterval).Before(deadline) {
				return DirectoryEvidence{}, attempts, true, err
			}
			if sleepErr := s.sleep(ctx, options.RetryInterval); sleepErr != nil {
				return DirectoryEvidence{}, attempts, false, sleepErr
			}
		}
	}
	return DirectoryEvidence{}, attempts, false,
		uerror.New(pb.ErrorCode_INTERNAL, "复核查询未取得可用证据")
}

// claimReviewBatch 在一个租户写事务内同步候选索引并认领至多一个批次的员工。
func (s *ReviewService) claimReviewBatch(
	ctx context.Context,
	token string,
	sweepDeadline time.Time,
	attempted map[string]struct{},
) (*reviewClaim, error) {
	var claim *reviewClaim
	err := s.store.withTenantTx(ctx, s.config.TenantKey, func(ctx context.Context, tx *tenantTx) error {
		store, err := reviewWorkStore(tx)
		if err != nil {
			return err
		}
		planned, err := s.planReviewClaim(ctx, store, tx, token, sweepDeadline, attempted)
		if err != nil {
			return err
		}
		claim = planned
		return nil
	})
	if err != nil {
		return nil, err
	}
	if claim == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "认领复核批次失败: 未生成租约计划")
	}
	return claim, nil
}

// reviewWorkStore 取出当前权威事务实现的复核工作项读写原语。
func reviewWorkStore(tx *tenantTx) (IReviewWorkStore, error) {
	if tx == nil || tx.backend == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "复核失败: 权威事务缺失")
	}
	store, ok := tx.backend.(IReviewWorkStore)
	if !ok {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "复核失败: 权威事务未提供复核工作项原语")
	}
	return store, nil
}

// planReviewClaim 在已取得租户写锁的快照上同步工作项、筛出到期员工并写入租约。
func (s *ReviewService) planReviewClaim(
	ctx context.Context,
	store IReviewWorkStore,
	tx *tenantTx,
	token string,
	sweepDeadline time.Time,
	attempted map[string]struct{},
) (*reviewClaim, error) {
	start := tx.readAt
	deadline := start.Add(s.config.Options.BatchTimeout)
	if sweepDeadline.Before(deadline) {
		deadline = sweepDeadline
	}
	leaseExpiresAt := start.Add(s.config.LeaseDuration)
	byKey, candidates, err := syncReviewWorkItems(
		ctx, store, s.config.TenantKey, tx.snapshot, start,
	)
	if err != nil {
		return nil, err
	}
	itemsByEmployee := make(map[string][]*pb.AdminReviewWorkItemModel)
	lastAttempt := make(map[string]int64)
	for _, item := range byKey {
		if item == nil {
			continue
		}
		itemsByEmployee[item.UnionId] = append(itemsByEmployee[item.UnionId], item)
		if item.LastAttemptAt > lastAttempt[item.UnionId] {
			lastAttempt[item.UnionId] = item.LastAttemptAt
		}
	}
	nowMicros := start.UnixMicro()
	due := make([]*reviewCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		items := itemsByEmployee[candidate.unionID]
		if len(items) == 0 || reviewHasActiveLease(items, nowMicros) {
			continue
		}
		// 本轮已认领过的员工即使 DueAfter 很短也不在同一轮的后续内部批次重复放行。
		if _, seen := attempted[candidate.unionID]; seen {
			continue
		}
		if !s.reviewDue(candidate, nowMicros) {
			continue
		}
		due = append(due, candidate)
	}
	sort.Slice(due, func(i, j int) bool {
		left, right := due[i], due[j]
		// 从未尝试或上次尝试更早者优先；同次尝试按最近成功核验更早者优先，失败者自然顺延。
		if lastAttempt[left.unionID] != lastAttempt[right.unionID] {
			return lastAttempt[left.unionID] < lastAttempt[right.unionID]
		}
		if left.lastVerifiedAt != right.lastVerifiedAt {
			return left.lastVerifiedAt < right.lastVerifiedAt
		}
		return left.unionID < right.unionID
	})
	if worst := reviewQueueWorst(s.config, len(due)); worst > 0 {
		remaining := sweepDeadline.Sub(start)
		if remaining <= 0 || worst > remaining {
			return nil, uerror.Errorf(
				pb.ErrorCode_INTERNAL,
				"复核整轮总预算不足: 到期员工 %d 名按最坏串行耗时 %v 超过剩余预算 %v: %w",
				len(due), worst, remaining, errReviewBudgetExhausted,
			)
		}
	}
	selected := due
	if len(selected) > s.config.Options.BatchSize {
		selected = selected[:s.config.Options.BatchSize]
	}
	claim := &reviewClaim{
		token:          token,
		startedAt:      start,
		deadline:       deadline,
		leaseExpiresAt: leaseExpiresAt,
		backlogged:     len(due) - len(selected),
	}
	assignment := reviewLeaseAssignment{
		token:     token,
		expiresAt: leaseExpiresAt.UnixMicro(),
		now:       nowMicros,
	}
	for _, candidate := range selected {
		if err := assignReviewLease(
			ctx, store, itemsByEmployee[candidate.unionID], assignment,
		); err != nil {
			return nil, err
		}
		claim.employees = append(claim.employees, reviewClaimedEmployee{
			unionID:         candidate.unionID,
			accountID:       candidate.accountID,
			evidenceVersion: candidate.evidenceVersion,
			reasons:         candidate.reasons(),
		})
	}
	return claim, nil
}

// reviewHasActiveLease 判断一组同员工工作项是否仍有未到期租约。
func reviewHasActiveLease(items []*pb.AdminReviewWorkItemModel, nowMicros int64) bool {
	for _, item := range items {
		if item != nil && item.LeaseOwner != "" && item.LeaseExpiresAt > nowMicros {
			return true
		}
	}
	return false
}

// reviewDue 判断员工是否到期：待归属独立持续跟进，其余按最近成功核验时间计算。
func (s *ReviewService) reviewDue(candidate *reviewCandidate, nowMicros int64) bool {
	if candidate.pending || candidate.lastVerifiedAt == 0 {
		return true
	}
	return nowMicros >= candidate.lastVerifiedAt+s.config.DueAfter.Microseconds()
}

// reviewLeaseAssignment 描述一次原子认领写入的租约持有者、到期时间与当前时间。
type reviewLeaseAssignment struct {
	token     string
	expiresAt int64
	now       int64
}

// assignReviewLease 为同一员工的工作项写入相同租约并累计认领批次次数。
func assignReviewLease(
	ctx context.Context,
	store IReviewWorkStore,
	items []*pb.AdminReviewWorkItemModel,
	assignment reviewLeaseAssignment,
) error {
	for _, item := range items {
		if item == nil {
			continue
		}
		item.LeaseOwner = assignment.token
		item.LeaseExpiresAt = assignment.expiresAt
		// AttemptCount 记录认领批次次数；单批内的目录重试次数见 ReviewItemResult.Attempts。
		item.AttemptCount++
		item.LastAttemptAt = assignment.now
		item.UpdatedAt = assignment.now
		if err := store.SaveReviewWorkItem(ctx, item); err != nil {
			return err
		}
	}
	return nil
}

// reviewWorkKey 以员工和原因构造工作项内存索引键。
func reviewWorkKey(unionID string, reason pb.AdminReviewReason) string {
	return unionID + "\x00" + strconv.Itoa(int(reason))
}

// syncReviewWorkItems 按当前权威快照补齐候选工作项并删除已离开复核集合的工作项。
func syncReviewWorkItems(
	ctx context.Context,
	store IReviewWorkStore,
	tenant string,
	snapshot *AuthoritativeSnapshot,
	now time.Time,
) (map[string]*pb.AdminReviewWorkItemModel, map[string]*reviewCandidate, error) {
	candidates, err := reviewCandidates(snapshot, now)
	if err != nil {
		return nil, nil, err
	}
	listed, err := store.ListReviewWorkItems(ctx, tenant)
	if err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]*pb.AdminReviewWorkItemModel, len(listed))
	for _, item := range listed {
		if item == nil {
			continue
		}
		candidate := candidates[item.UnionId]
		if candidate == nil || !reviewContainsReason(candidate.reasons(), item.Reason) {
			if err := store.DeleteReviewWorkItem(ctx, tenant, item.UnionId, item.Reason); err != nil {
				return nil, nil, err
			}
			continue
		}
		byKey[reviewWorkKey(item.UnionId, item.Reason)] = item
	}
	unions := make([]string, 0, len(candidates))
	for unionID := range candidates {
		unions = append(unions, unionID)
	}
	sort.Strings(unions)
	nowMicros := now.UnixMicro()
	for _, unionID := range unions {
		for _, reason := range candidates[unionID].reasons() {
			key := reviewWorkKey(unionID, reason)
			if _, exists := byKey[key]; exists {
				continue
			}
			item := &pb.AdminReviewWorkItemModel{
				TenantKey: tenant,
				UnionId:   unionID,
				Reason:    reason,
				CreatedAt: nowMicros,
				UpdatedAt: nowMicros,
			}
			if err := store.SaveReviewWorkItem(ctx, item); err != nil {
				return nil, nil, err
			}
			byKey[key] = item
		}
	}
	return byKey, candidates, nil
}

// reviewContainsReason 判断原因切片是否包含指定复核原因。
func reviewContainsReason(reasons []pb.AdminReviewReason, want pb.AdminReviewReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

// reviewCandidates 从权威快照生成复核集合：有效会话持有者与待归属账号按员工去重。
func reviewCandidates(
	snapshot *AuthoritativeSnapshot,
	now time.Time,
) (map[string]*reviewCandidate, error) {
	liveAccounts := make(map[string]struct{})
	for _, session := range snapshot.Sessions {
		if reviewSessionIsLive(snapshot, session, now) {
			liveAccounts[session.AccountId] = struct{}{}
		}
	}
	candidates := make(map[string]*reviewCandidate)
	for _, account := range snapshot.Accounts {
		if account == nil || account.TenantKey != snapshot.TenantKey {
			continue
		}
		_, hasSession := liveAccounts[account.Id]
		pending := account.QualificationState ==
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING
		if !hasSession && !pending {
			continue
		}
		if strings.TrimSpace(account.UnionId) == "" {
			return nil, uerror.New(pb.ErrorCode_INTERNAL, "复核候选账号缺少 union_id")
		}
		if _, exists := candidates[account.UnionId]; exists {
			return nil, uerror.New(pb.ErrorCode_INTERNAL, "复核候选存在重复员工")
		}
		candidates[account.UnionId] = &reviewCandidate{
			unionID:         account.UnionId,
			accountID:       account.Id,
			evidenceVersion: account.EvidenceVersion,
			lastVerifiedAt:  account.LastVerifiedAt,
			session:         hasSession,
			pending:         pending,
		}
	}
	return candidates, nil
}

// reviewSessionIsLive 判断会话是否仍属于有效会话集合；资格新鲜度暂拒不在此排除。
func reviewSessionIsLive(
	snapshot *AuthoritativeSnapshot,
	session *pb.AdminSessionModel,
	now time.Time,
) bool {
	if snapshot == nil || session == nil || session.TenantKey != snapshot.TenantKey {
		return false
	}
	if session.RevokedAt != 0 {
		return false
	}
	nowMicros := now.UnixMicro()
	if session.AbsoluteExpiresAt <= nowMicros {
		return false
	}
	if session.LastQualifiedActivityAt <= 0 ||
		nowMicros >= session.LastQualifiedActivityAt+_SESSION_IDLE_LIMIT.Microseconds() {
		return false
	}
	account := findSessionAccountByID(snapshot, session.AccountId)
	if account == nil || account.AccountGeneration != session.AccountGeneration {
		return false
	}
	return RequireSessionSecurityGeneration(snapshot, session) == nil
}

// reviewDesiredReasonsForUnion 在最新权威快照上计算某员工仍应持有的复核原因。
func reviewDesiredReasonsForUnion(
	snapshot *AuthoritativeSnapshot,
	unionID string,
	now time.Time,
) ([]pb.AdminReviewReason, error) {
	account, err := findQualificationAccount(snapshot, snapshot.TenantKey, unionID)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, nil
	}
	candidate := &reviewCandidate{
		unionID:         account.UnionId,
		accountID:       account.Id,
		evidenceVersion: account.EvidenceVersion,
		lastVerifiedAt:  account.LastVerifiedAt,
		pending: account.QualificationState ==
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING,
	}
	for _, session := range snapshot.Sessions {
		if session != nil && session.TenantKey == snapshot.TenantKey &&
			session.AccountId == account.Id && reviewSessionIsLive(snapshot, session, now) {
			candidate.session = true
			break
		}
	}
	return candidate.reasons(), nil
}

// releaseReviewLeases 释放本批次持有且未被他人接管的租约；unionIDs 为空表示全部。
func (s *ReviewService) releaseReviewLeases(
	ctx context.Context,
	token string,
	unionIDs []string,
) error {
	var wanted map[string]struct{}
	if unionIDs != nil {
		wanted = make(map[string]struct{}, len(unionIDs))
		for _, unionID := range unionIDs {
			wanted[unionID] = struct{}{}
		}
	}
	return s.store.withTenantTx(ctx, s.config.TenantKey, func(ctx context.Context, tx *tenantTx) error {
		store, err := reviewWorkStore(tx)
		if err != nil {
			return err
		}
		items, err := store.ListReviewWorkItems(ctx, s.config.TenantKey)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item == nil || item.LeaseOwner != token {
				continue
			}
			if wanted != nil {
				if _, ok := wanted[item.UnionId]; !ok {
					continue
				}
			}
			item.LeaseOwner = ""
			item.LeaseExpiresAt = 0
			item.UpdatedAt = tx.readAt.UnixMicro()
			if err := store.SaveReviewWorkItem(ctx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

// reconcileReviewedEmployee 在权威合并后按最新快照释放本批租约并校正该员工的原因集合。
func (s *ReviewService) reconcileReviewedEmployee(
	ctx context.Context,
	token string,
	unionID string,
) error {
	return s.store.withTenantTx(ctx, s.config.TenantKey, func(ctx context.Context, tx *tenantTx) error {
		store, err := reviewWorkStore(tx)
		if err != nil {
			return err
		}
		items, err := store.ListReviewWorkItems(ctx, s.config.TenantKey)
		if err != nil {
			return err
		}
		desiredReasons, err := reviewDesiredReasonsForUnion(tx.snapshot, unionID, tx.readAt)
		if err != nil {
			return err
		}
		desired := make(map[pb.AdminReviewReason]struct{}, len(desiredReasons))
		for _, reason := range desiredReasons {
			desired[reason] = struct{}{}
		}
		existing := make(map[pb.AdminReviewReason]*pb.AdminReviewWorkItemModel)
		for _, item := range items {
			if item != nil && item.UnionId == unionID {
				existing[item.Reason] = item
			}
		}
		nowMicros := tx.readAt.UnixMicro()
		for reason, item := range existing {
			if _, ok := desired[reason]; !ok {
				if err := store.DeleteReviewWorkItem(ctx, s.config.TenantKey, unionID, reason); err != nil {
					return err
				}
				continue
			}
			if item.LeaseOwner != token {
				continue
			}
			item.LeaseOwner = ""
			item.LeaseExpiresAt = 0
			item.UpdatedAt = nowMicros
			if err := store.SaveReviewWorkItem(ctx, item); err != nil {
				return err
			}
		}
		for _, reason := range desiredReasons {
			if _, ok := existing[reason]; ok {
				continue
			}
			item := &pb.AdminReviewWorkItemModel{
				TenantKey:     s.config.TenantKey,
				UnionId:       unionID,
				Reason:        reason,
				AttemptCount:  1,
				LastAttemptAt: nowMicros,
				CreatedAt:     nowMicros,
				UpdatedAt:     nowMicros,
			}
			if err := store.SaveReviewWorkItem(ctx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

// reviewWorkItemRow 是 admin_review_work_items 的 SQL 读写行，时间经 dbTime 与 Unix 微秒互转。
type reviewWorkItemRow struct {
	TenantKey      string
	UnionId        string
	Reason         uint8
	LeaseOwner     string
	LeaseExpiresAt dbTime
	AttemptCount   uint32
	LastAttemptAt  dbTime
	CreatedAt      dbTime
	UpdatedAt      dbTime
}

// reviewWorkItemRowFromModel 把 protobuf 复核工作项模型转换为 SQL 写入行。
func reviewWorkItemRowFromModel(item *pb.AdminReviewWorkItemModel) reviewWorkItemRow {
	return reviewWorkItemRow{
		TenantKey:      item.TenantKey,
		UnionId:        item.UnionId,
		Reason:         uint8(item.Reason),
		LeaseOwner:     item.LeaseOwner,
		LeaseExpiresAt: dbTime(item.LeaseExpiresAt),
		AttemptCount:   item.AttemptCount,
		LastAttemptAt:  dbTime(item.LastAttemptAt),
		CreatedAt:      dbTime(item.CreatedAt),
		UpdatedAt:      dbTime(item.UpdatedAt),
	}
}

// toModel 把 SQL 行还原为 protobuf 复核工作项模型。
func (r *reviewWorkItemRow) toModel() *pb.AdminReviewWorkItemModel {
	return &pb.AdminReviewWorkItemModel{
		TenantKey:      r.TenantKey,
		UnionId:        r.UnionId,
		Reason:         pb.AdminReviewReason(r.Reason),
		LeaseOwner:     r.LeaseOwner,
		LeaseExpiresAt: int64(r.LeaseExpiresAt),
		AttemptCount:   r.AttemptCount,
		LastAttemptAt:  int64(r.LastAttemptAt),
		CreatedAt:      int64(r.CreatedAt),
		UpdatedAt:      int64(r.UpdatedAt),
	}
}

var _ IReviewWorkStore = (*gormTenantTransaction)(nil)

// ListReviewWorkItems 以参数化查询读取租户全部复核工作项，写事务追加当前读行锁。
func (t *gormTenantTransaction) ListReviewWorkItems(
	ctx context.Context,
	tenantKey string,
) ([]*pb.AdminReviewWorkItemModel, error) {
	query := t.tx.WithContext(ctx).
		Table(_TABLE_REVIEW_WORK_ITEMS).
		Where("tenant_key = ?", tenantKey).
		Order("union_id, reason")
	if t.useRowLocks {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []reviewWorkItemRow
	if err := query.Find(&rows).Error; err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取复核工作项失败: %w", err)
	}
	items := make([]*pb.AdminReviewWorkItemModel, 0, len(rows))
	for index := range rows {
		items = append(items, rows[index].toModel())
	}
	return items, nil
}

// SaveReviewWorkItem 以（租户、员工、原因）主键插入或更新复核工作项与租约。
func (t *gormTenantTransaction) SaveReviewWorkItem(
	ctx context.Context,
	item *pb.AdminReviewWorkItemModel,
) error {
	if item == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "保存复核工作项失败: 工作项为空")
	}
	row := reviewWorkItemRowFromModel(item)
	result := t.tx.WithContext(ctx).
		Table(_TABLE_REVIEW_WORK_ITEMS).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_key"}, {Name: "union_id"}, {Name: "reason"},
			},
			DoUpdates: clause.AssignmentColumns([]string{
				"lease_owner", "lease_expires_at", "attempt_count",
				"last_attempt_at", "created_at", "updated_at",
			}),
		}).
		Create(&row)
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "保存复核工作项失败: %w", result.Error)
	}
	return nil
}

// DeleteReviewWorkItem 按主键删除不再进入复核集合的工作项。
func (t *gormTenantTransaction) DeleteReviewWorkItem(
	ctx context.Context,
	tenantKey, unionID string,
	reason pb.AdminReviewReason,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_REVIEW_WORK_ITEMS).
		Where("tenant_key = ? AND union_id = ? AND reason = ?", tenantKey, unionID, uint8(reason)).
		Delete(&reviewWorkItemRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除复核工作项失败: %w", result.Error)
	}
	return nil
}

// IReviewBatchRunner 是复核循环执行单批的使用方接口。
type IReviewBatchRunner interface {
	// RecheckBatch 执行一次有界复核批次。
	RecheckBatch(ctx context.Context) (ReviewBatchResult, error)
}

var _ IReviewBatchRunner = (*ReviewService)(nil)

// reviewWindowBudgetProvider 由能给出最坏复核结果时延的执行器实现，供循环校验总上限。
type reviewWindowBudgetProvider interface {
	reviewWindowBudget() time.Duration
}

var _ reviewWindowBudgetProvider = (*ReviewService)(nil)

// reviewWaiter 等待下一轮复核或取消，返回 false 表示已取消。
type reviewWaiter func(ctx context.Context, delay time.Duration) bool

// reviewLoopState 是复核循环的生命周期状态。
type reviewLoopState uint8

const (
	_REVIEW_LOOP_NEW reviewLoopState = iota
	_REVIEW_LOOP_RUNNING
	_REVIEW_LOOP_STOPPING
	_REVIEW_LOOP_STOPPED
)

// ReviewLoop 是可取消且可停止的后台复核循环；Start/Stop 满足进程组件启停契约。
type ReviewLoop struct {
	runner        IReviewBatchRunner // 单批执行入口
	interval      time.Duration      // 无可立即续跑积压时的等待间隔
	logger        *slog.Logger       // 结构化日志记录器
	wait          reviewWaiter       // 可注入的等待实现，测试用于受控推进
	mu            sync.Mutex
	state         reviewLoopState
	cancel        context.CancelFunc
	done          chan struct{}
	terminalErr   error
	firstBatchErr error
	batchErrCount int
	stopErr       error
}

// Start 启动后台循环；生命周期不随启动上下文取消，使用 Stop 或 Run 的上下文控制停止。
func (l *ReviewLoop) Start(ctx context.Context) error {
	if l == nil || l.runner == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "启动复核循环失败: 复核循环未配置")
	}
	if err := nonNilContext(ctx).Err(); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "启动复核循环失败: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != _REVIEW_LOOP_NEW {
		return uerror.New(pb.ErrorCode_INTERNAL, "启动复核循环失败: 复核循环只能启动一次")
	}
	l.state = _REVIEW_LOOP_RUNNING
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(nonNilContext(ctx)))
	l.cancel = cancel
	done := make(chan struct{})
	l.done = done
	go l.run(loopCtx, done)
	return nil
}

// run 是受托管的后台协程入口，在所有退出路径关闭 done 并把 panic 记录为终止错误。
func (l *ReviewLoop) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	defer func() {
		if recovered := recover(); recovered != nil {
			l.logger.Error(
				"复核循环异常退出",
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
			l.mu.Lock()
			l.terminalErr = uerror.New(pb.ErrorCode_INTERNAL, "复核循环异常退出")
			l.mu.Unlock()
		}
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		result, err := l.runner.RecheckBatch(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			l.recordBatchError(err)
			l.logger.Error("复核批次失败", "error", err)
		} else {
			if itemErr := reviewBatchResultError(result); itemErr != nil {
				l.recordBatchError(itemErr)
				l.logger.Error("复核批次存在失败条目", "error", itemErr)
			}
			if result.Backlogged > 0 {
				// 还有到期员工未认领时立即续跑，避免批大小限制把排队时间拖出撤权上限。
				continue
			}
		}
		wait := l.wait
		if wait == nil {
			wait = reviewWait
		}
		if !wait(ctx, l.interval) {
			return
		}
	}
}

// recordBatchError 保留首个批次级错误及累计次数，由 Stop 通过返回值报告调用方。
func (l *ReviewLoop) recordBatchError(err error) {
	l.mu.Lock()
	if l.firstBatchErr == nil {
		l.firstBatchErr = err
	}
	l.batchErrCount++
	l.mu.Unlock()
}

// reviewBatchResultError 把条目级查询、合并与收尾错误汇总成后台循环可报告的错误；
// 失败员工的工作项继续保留，由后续批次重试。
func reviewBatchResultError(result ReviewBatchResult) error {
	failures := make([]error, 0)
	for _, item := range result.Items {
		if item.Status == ReviewItemFailed && item.Err != nil {
			failures = append(failures, uerror.Errorf(
				pb.ErrorCode_INTERNAL, "员工 %s 复核失败: %w", item.UnionID, item.Err,
			))
		}
		if item.CleanupErr != nil {
			failures = append(failures, uerror.Errorf(
				pb.ErrorCode_INTERNAL, "员工 %s 复核收尾失败: %w", item.UnionID, item.CleanupErr,
			))
		}
	}
	return errors.Join(failures...)
}

// reviewWait 是默认的定时等待实现。
func reviewWait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Stop 取消在途批次并等待循环退出；可重复调用，ctx 到期只报告超时而不虚构已停止。
func (l *ReviewLoop) Stop(ctx context.Context) error {
	if l == nil {
		return nil
	}
	ctx = nonNilContext(ctx)
	l.mu.Lock()
	switch l.state {
	case _REVIEW_LOOP_NEW:
		l.state = _REVIEW_LOOP_STOPPED
		l.mu.Unlock()
		return nil
	case _REVIEW_LOOP_STOPPED:
		err := l.stopErr
		l.mu.Unlock()
		return err
	case _REVIEW_LOOP_RUNNING, _REVIEW_LOOP_STOPPING:
		if l.state == _REVIEW_LOOP_RUNNING {
			l.state = _REVIEW_LOOP_STOPPING
			l.cancel()
		}
		done := l.done
		l.mu.Unlock()
		select {
		case <-done:
			l.mu.Lock()
			if l.state != _REVIEW_LOOP_STOPPED {
				l.state = _REVIEW_LOOP_STOPPED
				l.stopErr = l.combinedStopErrorLocked()
			}
			err := l.stopErr
			l.mu.Unlock()
			return err
		case <-ctx.Done():
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "停止复核循环超时: %w", ctx.Err())
		}
	default:
		l.mu.Unlock()
		return uerror.New(pb.ErrorCode_INTERNAL, "停止复核循环失败: 状态未知")
	}
}

// combinedStopErrorLocked 汇总后台协程的终止错误与批次级错误，避免只记日志后静默继续。
func (l *ReviewLoop) combinedStopErrorLocked() error {
	if l.firstBatchErr == nil {
		return l.terminalErr
	}
	summary := uerror.Errorf(
		pb.ErrorCode_INTERNAL,
		"复核循环累计 %d 个批次级错误: %w",
		l.batchErrCount,
		l.firstBatchErr,
	)
	return errors.Join(l.terminalErr, summary)
}

// Run 同步运行循环直到调用上下文取消，再正常停止并返回终止错误。
func (l *ReviewLoop) Run(ctx context.Context) error {
	ctx = nonNilContext(ctx)
	if err := l.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	return l.Stop(context.WithoutCancel(ctx))
}

// newReviewLoop 用显式注入的批执行器、间隔与日志器创建复核循环。
func newReviewLoop(
	runner IReviewBatchRunner,
	interval time.Duration,
	logger *slog.Logger,
) (*ReviewLoop, error) {
	if runner == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核循环失败: 批执行器未配置")
	}
	if interval <= 0 {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建复核循环失败: 轮询间隔必须大于 0")
	}
	if budgeted, ok := runner.(reviewWindowBudgetProvider); ok &&
		interval+budgeted.reviewWindowBudget() > _MAX_REVIEW_BUDGET {
		return nil, uerror.New(
			pb.ErrorCode_INTERNAL,
			"创建复核循环失败: 轮询间隔与复核到期、租约接管、整轮总预算之和不得超过 15 分钟",
		)
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ReviewLoop{
		runner:   runner,
		interval: interval,
		logger:   logger,
		wait:     reviewWait,
	}, nil
}

var _ interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
} = (*ReviewLoop)(nil)
