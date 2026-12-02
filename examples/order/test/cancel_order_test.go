package order_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
)

// 本文件锁定取消订单用例的关键契约：
// 允许场景必须写库并发布事件，且先写库后发布；拒绝场景必须不写库、不发布事件、不改状态；
// 写库失败时不得发布事件（避免幽灵事件）。

// TestExecuteCancelsPendingOrder 验证待发货订单取消成功：返回已取消状态、写库一次、发布一次事件。
func TestExecuteCancelsPendingOrder(t *testing.T) {
	cancel := newCancelCase(t)
	cancel.putCustomer(mustCustomer(t, "customer-1", domain.Standard))
	cancel.putOrder(mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false))

	rsp, err := cancel.execute("order-1")
	if err != nil {
		t.Fatalf("Execute() error = %v, want nil", err)
	}
	if rsp.OrderID != "order-1" {
		t.Fatalf("rsp.OrderID = %q, want %q", rsp.OrderID, "order-1")
	}
	if rsp.Status != string(domain.Cancelled) {
		t.Fatalf("rsp.Status = %q, want %q", rsp.Status, domain.Cancelled)
	}
	if cancel.orders.saveCalls != 1 {
		t.Fatalf("订单写库次数 = %d, want 1", cancel.orders.saveCalls)
	}
	if got := cancel.storedOrder("order-1").Status(); got != domain.Cancelled {
		t.Fatalf("仓储中的订单状态 = %q, want %q", got, domain.Cancelled)
	}
	if cancel.publisher.calls != 1 || len(cancel.publisher.events) != 1 {
		t.Fatalf("发布事件次数 = %d（事件 %d 个）, want 1", cancel.publisher.calls, len(cancel.publisher.events))
	}

	event, ok := cancel.publisher.events[0].(domain.OrderCancelled)
	if !ok {
		t.Fatalf("发布的事件类型 = %T, want %T", cancel.publisher.events[0], domain.OrderCancelled{})
	}
	if got := event.OrderID().String(); got != "order-1" {
		t.Fatalf("event.OrderID() = %q, want %q", got, "order-1")
	}
	if got := event.Amount().Cents(); got != 8_000 {
		t.Fatalf("event.Amount().Cents() = %d, want %d", got, 8_000)
	}
	if got := strings.Join(cancel.trace, ","); got != "save,publish" {
		t.Fatalf("写库与发布顺序 = %q, want %q", got, "save,publish")
	}
}

// TestExecuteCancelsShippedGoldOrderAtLimit 验证已发货金牌客户金额恰好等于上限时取消成功（边界值）。
func TestExecuteCancelsShippedGoldOrderAtLimit(t *testing.T) {
	cancel := newCancelCase(t)
	cancel.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
	cancel.putOrder(mustOrder(t, "order-gold", "customer-gold", shippedLimitCents, testCurrency, true))

	rsp, err := cancel.execute("order-gold")
	if err != nil {
		t.Fatalf("Execute() error = %v, want nil at the limit", err)
	}
	if rsp.Status != string(domain.Cancelled) {
		t.Fatalf("rsp.Status = %q, want %q", rsp.Status, domain.Cancelled)
	}
	if got := cancel.storedOrder("order-gold").Status(); got != domain.Cancelled {
		t.Fatalf("仓储中的订单状态 = %q, want %q", got, domain.Cancelled)
	}
	if cancel.publisher.calls != 1 {
		t.Fatalf("发布事件次数 = %d, want 1", cancel.publisher.calls)
	}
}

// TestExecuteRejectsWithoutSavingOrPublishing 验证所有拒绝路径都不写库、不发布事件、不改状态。
func TestExecuteRejectsWithoutSavingOrPublishing(t *testing.T) {
	cases := []struct {
		name       string
		orderID    string
		prepare    func(t *testing.T, cancel *cancelCase)
		wantErr    error
		wantStatus domain.OrderStatus
	}{
		{
			name:    "已发货金牌客户金额超过上限",
			orderID: "order-gold",
			prepare: func(t *testing.T, cancel *cancelCase) {
				cancel.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
				cancel.putOrder(mustOrder(t, "order-gold", "customer-gold", shippedLimitCents+1, testCurrency, true))
			},
			wantErr:    domain.ErrCancellationNotAllowed,
			wantStatus: domain.Shipped,
		},
		{
			name:    "已发货普通客户",
			orderID: "order-standard",
			prepare: func(t *testing.T, cancel *cancelCase) {
				cancel.putCustomer(mustCustomer(t, "customer-standard", domain.Standard))
				cancel.putOrder(mustOrder(t, "order-standard", "customer-standard", 8_000, testCurrency, true))
			},
			wantErr:    domain.ErrCancellationNotAllowed,
			wantStatus: domain.Shipped,
		},
		{
			name:    "订单已取消",
			orderID: "order-cancelled",
			prepare: func(t *testing.T, cancel *cancelCase) {
				customer := mustCustomer(t, "customer-1", domain.Standard)
				cancel.putCustomer(customer)
				order := mustOrder(t, "order-cancelled", "customer-1", 8_000, testCurrency, false)
				cancel.putOrder(mustCancelledOrder(t, order, customer, cancel.policy))
			},
			wantErr:    domain.ErrCancellationNotAllowed,
			wantStatus: domain.Cancelled,
		},
		{
			name:    "订单币种与政策不一致",
			orderID: "order-usd",
			prepare: func(t *testing.T, cancel *cancelCase) {
				cancel.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
				cancel.putOrder(mustOrder(t, "order-usd", "customer-gold", 8_000, "USD", true))
			},
			wantErr:    domain.ErrCurrencyMismatch,
			wantStatus: domain.Shipped,
		},
		{
			name:    "订单不存在",
			orderID: "order-missing",
			prepare: func(t *testing.T, cancel *cancelCase) {},
			wantErr: domain.ErrOrderNotFound,
		},
		{
			name:    "客户不存在",
			orderID: "order-1",
			prepare: func(t *testing.T, cancel *cancelCase) {
				cancel.putOrder(mustOrder(t, "order-1", "customer-missing", 8_000, testCurrency, false))
			},
			wantErr:    domain.ErrCustomerNotFound,
			wantStatus: domain.Pending,
		},
		{
			name:    "订单编号为空",
			orderID: " ",
			prepare: func(t *testing.T, cancel *cancelCase) {},
			wantErr: domain.ErrInvalidOrderID,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			cancel := newCancelCase(t)
			testCase.prepare(t, cancel)

			rsp, err := cancel.execute(testCase.orderID)
			if !errors.Is(err, testCase.wantErr) || rsp != (application.CancelOrderRsp{}) {
				t.Fatalf("拒绝响应 = %+v，错误 = %v；预期空响应和错误 %v", rsp, err, testCase.wantErr)
			}
			if cancel.orders.saveCalls != 0 {
				t.Fatalf("订单写库次数 = %d, want 0", cancel.orders.saveCalls)
			}
			if cancel.publisher.calls != 0 {
				t.Fatalf("发布事件次数 = %d, want 0", cancel.publisher.calls)
			}
			if testCase.wantStatus == "" {
				if id, err := domain.NewOrderID(testCase.orderID); err == nil {
					if _, err := cancel.orders.Get(context.Background(), id); !errors.Is(err, domain.ErrOrderNotFound) {
						t.Fatalf("读取不存在的订单 %q 返回错误 %v，预期 %v", id, err, domain.ErrOrderNotFound)
					}
				}
				return
			}
			if got := cancel.storedOrder(testCase.orderID).Status(); got != testCase.wantStatus {
				t.Fatalf("仓储中的订单状态 = %q, want %q", got, testCase.wantStatus)
			}
		})
	}
}

// TestExecuteFailureSideEffects 验证保存失败和发布失败时各自的状态及副作用边界。
func TestExecuteFailureSideEffects(t *testing.T) {
	failure := errors.New("依赖不可用")
	for _, testCase := range []struct {
		name       string
		saveErr    error
		publishErr error
		wantStatus domain.OrderStatus
		wantTrace  string
	}{
		{"保存失败不发布", failure, nil, domain.Pending, "save"},
		{"发布失败不回滚也不补发", nil, failure, domain.Cancelled, "save,publish"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			cancel := newCancelCase(t)
			cancel.putCustomer(mustCustomer(t, "customer-1", domain.Standard))
			cancel.putOrder(mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false))
			cancel.orders.saveErr = testCase.saveErr
			cancel.publisher.publishErr = testCase.publishErr

			rsp, err := cancel.execute("order-1")
			if !errors.Is(err, failure) || rsp != (application.CancelOrderRsp{}) {
				t.Fatalf("失败响应 = %+v，错误 = %v；预期空响应和错误 %v", rsp, err, failure)
			}
			if got := cancel.storedOrder("order-1").Status(); got != testCase.wantStatus {
				t.Fatalf("订单状态 = %q，预期 %q", got, testCase.wantStatus)
			}
			if testCase.publishErr != nil {
				cancel.publisher.publishErr = nil
				if _, err := cancel.execute("order-1"); !errors.Is(err, domain.ErrCancellationNotAllowed) {
					t.Fatalf("再次取消返回错误 %v，预期 %v", err, domain.ErrCancellationNotAllowed)
				}
			}
			if got := strings.Join(cancel.trace, ","); got != testCase.wantTrace || len(cancel.publisher.events) != 0 {
				t.Fatalf("调用顺序 = %q，发布成功的事件数 = %d；预期 %q 和 0", got, len(cancel.publisher.events), testCase.wantTrace)
			}
		})
	}
}
