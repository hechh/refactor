package order_test

import (
	"errors"
	"testing"

	"example.com/ddd/layering/domain"
)

// 本文件锁定“取消资格”的关键契约：
// 待发货订单一律可取消；已发货订单只有金牌客户且金额不超过上限时可取消；
// 批准绑定签发时的订单快照，状态变化后旧批准失效。

// TestApprovePendingOrderAllowsCancellation 验证待发货订单可取消，并产生携带正确字段的领域事件。
func TestApprovePendingOrderAllowsCancellation(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-1", domain.Standard)
	order := mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false)

	approval, err := policy.Approve(order, customer)
	if err != nil {
		t.Fatalf("Approve() error = %v, want nil", err)
	}
	event, err := order.Cancel(approval)
	if err != nil {
		t.Fatalf("Cancel() error = %v, want nil", err)
	}

	if got := order.Status(); got != domain.Cancelled {
		t.Fatalf("Status() = %q, want %q", got, domain.Cancelled)
	}
	if got := event.Name(); got != "order.cancelled" {
		t.Fatalf("event.Name() = %q, want %q", got, "order.cancelled")
	}
	if got := event.OrderID().String(); got != "order-1" {
		t.Fatalf("event.OrderID() = %q, want %q", got, "order-1")
	}
	if got := event.CustomerID().String(); got != "customer-1" {
		t.Fatalf("event.CustomerID() = %q, want %q", got, "customer-1")
	}
	if got := event.Amount().Cents(); got != 8_000 {
		t.Fatalf("event.Amount().Cents() = %d, want %d", got, 8_000)
	}
	if got := event.Amount().Currency(); got != testCurrency {
		t.Fatalf("event.Amount().Currency() = %q, want %q", got, testCurrency)
	}
}

// TestApproveShippedGoldOrderAtLimitAllowsCancellation 验证金额恰好等于上限时允许取消（边界值）。
func TestApproveShippedGoldOrderAtLimitAllowsCancellation(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-gold", domain.Gold)
	order := mustOrder(t, "order-gold", "customer-gold", shippedLimitCents, testCurrency, true)

	approval, err := policy.Approve(order, customer)
	if err != nil {
		t.Fatalf("Approve() error = %v, want nil at the limit", err)
	}
	if _, err := order.Cancel(approval); err != nil {
		t.Fatalf("Cancel() error = %v, want nil at the limit", err)
	}
	if got := order.Status(); got != domain.Cancelled {
		t.Fatalf("Status() = %q, want %q", got, domain.Cancelled)
	}
}

// TestApproveShippedGoldOrderAboveLimitIsRejected 验证金额超过上限一分即拒绝，且状态不变。
func TestApproveShippedGoldOrderAboveLimitIsRejected(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-gold", domain.Gold)
	order := mustOrder(t, "order-gold", "customer-gold", shippedLimitCents+1, testCurrency, true)

	if _, err := policy.Approve(order, customer); !errors.Is(err, domain.ErrCancellationNotAllowed) {
		t.Fatalf("Approve() error = %v, want %v", err, domain.ErrCancellationNotAllowed)
	}
	if got := order.Status(); got != domain.Shipped {
		t.Fatalf("Status() = %q, want %q", got, domain.Shipped)
	}
}

// TestApproveShippedOrderForStandardCustomerIsRejected 验证普通客户即使金额在上限内也不能取消已发货订单。
func TestApproveShippedOrderForStandardCustomerIsRejected(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-standard", domain.Standard)
	order := mustOrder(t, "order-standard", "customer-standard", 8_000, testCurrency, true)

	if _, err := policy.Approve(order, customer); !errors.Is(err, domain.ErrCancellationNotAllowed) {
		t.Fatalf("Approve() error = %v, want %v", err, domain.ErrCancellationNotAllowed)
	}
}

// TestApproveOrderOfAnotherCustomerIsRejected 验证跨聚合身份校验：客户只能取消自己的订单。
func TestApproveOrderOfAnotherCustomerIsRejected(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	order := mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false)
	other := mustCustomer(t, "customer-2", domain.Gold)

	if _, err := policy.Approve(order, other); !errors.Is(err, domain.ErrOrderCustomerMismatch) {
		t.Fatalf("Approve() error = %v, want %v", err, domain.ErrOrderCustomerMismatch)
	}
}

// TestApproveCancelledOrderIsRejected 验证已取消订单不能再获得批准。
func TestApproveCancelledOrderIsRejected(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-1", domain.Standard)
	order := mustCancelledOrder(t, mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false), customer, policy)

	if _, err := policy.Approve(order, customer); !errors.Is(err, domain.ErrCancellationNotAllowed) {
		t.Fatalf("Approve() error = %v, want %v", err, domain.ErrCancellationNotAllowed)
	}
}

// TestApproveRejectsCurrencyMismatch 验证金额比较不做隐式汇率换算，币种不同直接拒绝。
func TestApproveRejectsCurrencyMismatch(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-gold", domain.Gold)
	order := mustOrder(t, "order-usd", "customer-gold", 8_000, "USD", true)

	if _, err := policy.Approve(order, customer); !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("Approve() error = %v, want %v", err, domain.ErrCurrencyMismatch)
	}
}

// TestCancelRejectsApprovalIssuedBeforeStatusChange 验证批准与签发时的快照绑定：
// 待发货时签发的批准，在订单发货后失效，不能用来取消已发货订单。
func TestCancelRejectsApprovalIssuedBeforeStatusChange(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-gold", domain.Gold)
	order := mustOrder(t, "order-1", "customer-gold", 8_000, testCurrency, false)

	approval, err := policy.Approve(order, customer)
	if err != nil {
		t.Fatalf("Approve() error = %v, want nil", err)
	}
	if err := order.Ship(); err != nil {
		t.Fatalf("Ship() error = %v, want nil", err)
	}

	if _, err := order.Cancel(approval); !errors.Is(err, domain.ErrInvalidCancellationApproval) {
		t.Fatalf("Cancel() error = %v, want %v", err, domain.ErrInvalidCancellationApproval)
	}
	if got := order.Status(); got != domain.Shipped {
		t.Fatalf("Status() = %q, want %q", got, domain.Shipped)
	}
}

// TestCancelRejectsSecondCancellation 验证取消幂等边界：同一批准不能重复取消。
func TestCancelRejectsSecondCancellation(t *testing.T) {
	policy := mustPolicy(t, shippedLimitCents, testCurrency)
	customer := mustCustomer(t, "customer-1", domain.Standard)
	order := mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false)

	approval, err := policy.Approve(order, customer)
	if err != nil {
		t.Fatalf("Approve() error = %v, want nil", err)
	}
	if _, err := order.Cancel(approval); err != nil {
		t.Fatalf("first Cancel() error = %v, want nil", err)
	}

	if _, err := order.Cancel(approval); !errors.Is(err, domain.ErrOrderAlreadyCancelled) {
		t.Fatalf("second Cancel() error = %v, want %v", err, domain.ErrOrderAlreadyCancelled)
	}
}

// TestNewCancellationPolicyRejectsNonPositiveLimit 验证政策上限必须大于零。
func TestNewCancellationPolicyRejectsNonPositiveLimit(t *testing.T) {
	if _, err := domain.NewCancellationPolicy(mustMoney(t, 0, testCurrency)); !errors.Is(err, domain.ErrInvalidCancellationLimit) {
		t.Fatalf("NewCancellationPolicy(0) error = %v, want %v", err, domain.ErrInvalidCancellationLimit)
	}
}
