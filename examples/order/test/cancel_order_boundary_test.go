package order_test

import (
	"testing"

	"example.com/ddd/layering/domain"
)

// TestExecuteShippedGoldBelowLimit 验证已发货金牌客户金额低于上限时允许取消。
// 这是验收清单 A-03 的缺口用例：既有测试只覆盖等于上限与超过上限。
func TestExecuteShippedGoldBelowLimit(t *testing.T) {
	cancel := newCancelCase(t)
	cancel.putCustomer(mustCustomer(t, "customer-gold", domain.Gold))
	cancel.putOrder(mustOrder(t, "order-gold", "customer-gold", shippedLimitCents-1, testCurrency, true))

	rsp, err := cancel.execute("order-gold")
	if err != nil {
		t.Fatalf("Execute() error = %v, want nil", err)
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
