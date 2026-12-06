package order_test

import (
	"context"
	"errors"
	"testing"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
	"example.com/ddd/layering/infrastructure/memory"
)

// previewCase 组装只读预检用例，记录订单保存次数以验证预检不写库。
type previewCase struct {
	t         *testing.T
	orders    *recordingOrderRepository
	customers *memory.CustomerRepository
	policy    domain.CancellationPolicy
	useCase   *application.PreviewCancellation
}

// newPreviewCase 创建预检测试上下文。
func newPreviewCase(t *testing.T) *previewCase {
	t.Helper()

	trace := make([]string, 0)
	preview := &previewCase{
		t:         t,
		customers: memory.NewCustomerRepository(),
		policy:    mustPolicy(t, shippedLimitCents, testCurrency),
	}
	preview.orders = &recordingOrderRepository{OrderRepository: memory.NewOrderRepository(), trace: &trace}
	preview.useCase = application.NewPreviewCancellation(preview.orders, preview.customers, preview.policy)
	return preview
}

// putOrder 预置订单，绕过记录层，不计入预检的保存次数。
func (preview *previewCase) putOrder(order domain.Order) {
	preview.t.Helper()
	if err := preview.orders.OrderRepository.Save(context.Background(), order); err != nil {
		preview.t.Fatalf("预置订单失败：%v", err)
	}
}

// putCustomer 预置客户。
func (preview *previewCase) putCustomer(customer domain.Customer) {
	preview.t.Helper()
	if err := preview.customers.Save(context.Background(), customer); err != nil {
		preview.t.Fatalf("预置客户失败：%v", err)
	}
}

// storedOrder 读取仓储中的订单。
func (preview *previewCase) storedOrder(orderID string) domain.Order {
	preview.t.Helper()
	order, err := preview.orders.Get(context.Background(), mustOrderID(preview.t, orderID))
	if err != nil {
		preview.t.Fatalf("读取订单失败：%v", err)
	}
	return order
}

// TestPreviewCancellationPendingOrderIsAllowed 验证待发货订单预检可取消，且预检不写库、不改状态。
func TestPreviewCancellationPendingOrderIsAllowed(t *testing.T) {
	preview := newPreviewCase(t)
	preview.putCustomer(mustCustomer(t, "customer-1", domain.Standard))
	preview.putOrder(mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-1"})
	if err != nil {
		t.Fatalf("Execute() error = %v, want nil", err)
	}
	if rsp.OrderID != "order-1" || !rsp.Cancellable {
		t.Fatalf("Execute() = %+v，want 订单 order-1 可取消", rsp)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
	if got := preview.storedOrder("order-1").Status(); got != domain.Pending {
		t.Fatalf("预检后订单状态 = %q, want %q", got, domain.Pending)
	}
}

// TestPreviewCancellationRejectsShippedStandardCustomer 验证已发货普通客户预检不可取消，且不写库、不改状态。
func TestPreviewCancellationRejectsShippedStandardCustomer(t *testing.T) {
	preview := newPreviewCase(t)
	preview.putCustomer(mustCustomer(t, "customer-standard", domain.Standard))
	preview.putOrder(mustOrder(t, "order-standard", "customer-standard", 8_000, testCurrency, true))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-standard"})
	if !errors.Is(err, domain.ErrCancellationNotAllowed) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrCancellationNotAllowed)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
	if got := preview.storedOrder("order-standard").Status(); got != domain.Shipped {
		t.Fatalf("预检后订单状态 = %q, want %q", got, domain.Shipped)
	}
}

// TestPreviewCancellationRejectsBlankOrderID 验证空白订单号直接拒绝，且不访问仓储。
func TestPreviewCancellationRejectsBlankOrderID(t *testing.T) {
	// 仓储传 nil：用例若在解析订单号前访问仓储会直接 panic，从而证明拒绝发生在入口。
	useCase := application.NewPreviewCancellation(nil, nil, mustPolicy(t, shippedLimitCents, testCurrency))

	rsp, err := useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "   "})
	if !errors.Is(err, domain.ErrInvalidOrderID) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrInvalidOrderID)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
}

// TestPreviewCancellationRejectsMissingOrder 验证订单不存在返回 ErrOrderNotFound，且不写库。
func TestPreviewCancellationRejectsMissingOrder(t *testing.T) {
	preview := newPreviewCase(t)

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-missing"})
	if !errors.Is(err, domain.ErrOrderNotFound) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrOrderNotFound)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
}

// TestPreviewCancellationRejectsMissingCustomer 验证客户不存在返回 ErrCustomerNotFound，订单状态不变。
func TestPreviewCancellationRejectsMissingCustomer(t *testing.T) {
	preview := newPreviewCase(t)
	preview.putOrder(mustOrder(t, "order-1", "customer-missing", 8_000, testCurrency, false))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-1"})
	if !errors.Is(err, domain.ErrCustomerNotFound) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrCustomerNotFound)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
	if got := preview.storedOrder("order-1").Status(); got != domain.Pending {
		t.Fatalf("预检后订单状态 = %q, want %q", got, domain.Pending)
	}
}

// TestPreviewCancellationRejectsCancelledOrder 验证已取消订单预检不可取消，状态保持已取消。
func TestPreviewCancellationRejectsCancelledOrder(t *testing.T) {
	preview := newPreviewCase(t)
	customer := mustCustomer(t, "customer-1", domain.Standard)
	preview.putCustomer(customer)
	preview.putOrder(mustCancelledOrder(t, mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false), customer, preview.policy))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-1"})
	if !errors.Is(err, domain.ErrCancellationNotAllowed) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrCancellationNotAllowed)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
	if got := preview.storedOrder("order-1").Status(); got != domain.Cancelled {
		t.Fatalf("预检后订单状态 = %q, want %q", got, domain.Cancelled)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
}

// TestPreviewCancellationAllowsShippedGoldAtLimit 验证已发货金牌客户金额恰好等于上限时预检允许（边界）。
func TestPreviewCancellationAllowsShippedGoldAtLimit(t *testing.T) {
	preview := newPreviewCase(t)
	preview.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
	preview.putOrder(mustOrder(t, "order-gold", "customer-gold", shippedLimitCents, testCurrency, true))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-gold"})
	if err != nil {
		t.Fatalf("Execute() error = %v, want nil at the limit", err)
	}
	if rsp.OrderID != "order-gold" || !rsp.Cancellable {
		t.Fatalf("Execute() = %+v，want 订单 order-gold 可取消", rsp)
	}
	if got := preview.storedOrder("order-gold").Status(); got != domain.Shipped {
		t.Fatalf("预检后订单状态 = %q, want %q", got, domain.Shipped)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
}

// TestPreviewCancellationRejectsCurrencyMismatch 验证订单币种与政策不一致时预检拒绝，不写库。
func TestPreviewCancellationRejectsCurrencyMismatch(t *testing.T) {
	preview := newPreviewCase(t)
	preview.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
	preview.putOrder(mustOrder(t, "order-usd", "customer-gold", 8_000, "USD", true))

	rsp, err := preview.useCase.Execute(context.Background(), application.PreviewCancellationReq{OrderID: "order-usd"})
	if !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("Execute() error = %v, want %v", err, domain.ErrCurrencyMismatch)
	}
	if rsp != (application.PreviewCancellationRsp{}) {
		t.Fatalf("Execute() = %+v，want 零值结果", rsp)
	}
	if preview.orders.saveCalls != 0 {
		t.Fatalf("预检写库次数 = %d, want 0", preview.orders.saveCalls)
	}
}
