package order_test

import (
	"testing"

	"example.com/ddd/layering/domain"
)

// BenchmarkCancellationPolicyApprove 记录取消资格裁决的本地基线。
// 只观测、不设阈值；替换的依赖为零，整个裁决在进程内纯计算。
func BenchmarkCancellationPolicyApprove(b *testing.B) {
	limit, err := domain.NewMoney(shippedLimitCents, testCurrency)
	if err != nil {
		b.Fatalf("NewMoney() error = %v, want nil", err)
	}
	policy, err := domain.NewCancellationPolicy(limit)
	if err != nil {
		b.Fatalf("NewCancellationPolicy() error = %v, want nil", err)
	}
	orderID, err := domain.NewOrderID("order-1")
	if err != nil {
		b.Fatalf("NewOrderID() error = %v, want nil", err)
	}
	customerID, err := domain.NewCustomerID("customer-1")
	if err != nil {
		b.Fatalf("NewCustomerID() error = %v, want nil", err)
	}
	total, err := domain.NewMoney(8_000, testCurrency)
	if err != nil {
		b.Fatalf("NewMoney() error = %v, want nil", err)
	}
	order, err := domain.NewOrder(orderID, customerID, total)
	if err != nil {
		b.Fatalf("NewOrder() error = %v, want nil", err)
	}
	customer, err := domain.NewCustomer(customerID, domain.Gold)
	if err != nil {
		b.Fatalf("NewCustomer() error = %v, want nil", err)
	}

	b.ReportAllocs()
	b.ResetTimer()

	var approval domain.CancellationApproval
	for index := 0; index < b.N; index++ {
		approval, err = policy.Approve(order, customer)
	}
	if err != nil {
		b.Fatalf("Approve() error = %v, want nil", err)
	}
	if approval == (domain.CancellationApproval{}) {
		b.Fatalf("Approve() 返回零值批准，基准路径未执行")
	}
}
