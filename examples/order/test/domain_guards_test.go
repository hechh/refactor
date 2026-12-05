package order_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"example.com/ddd/layering/domain"
	"example.com/ddd/layering/infrastructure/events"
)

// 本文件补齐领域守卫与基础设施发布的拒绝路径：
// 订单、客户、金额、客户编号的构造校验，订单状态迁移的拒绝分支，以及控制台发布的取消分支。
// 预期值取自领域契约注释与既有测试，不按实现分支反推。

// Test_NewOrder_RejectsInvalidInput 验证订单创建逐条拒绝原因，且失败时不返回部分构造的订单。
func Test_NewOrder_RejectsInvalidInput(t *testing.T) {
	validOrderID := mustOrderID(t, "order-1")
	validCustomerID := mustCustomerID(t, "customer-1")
	validMoney := mustMoney(t, 8_000, testCurrency)

	cases := []struct {
		name       string
		orderID    domain.OrderID
		customerID domain.CustomerID
		total      domain.Money
	}{
		{"订单编号为空", domain.OrderID{}, validCustomerID, validMoney},
		{"客户编号为空", validOrderID, domain.CustomerID{}, validMoney},
		{"金额为零", validOrderID, validCustomerID, domain.Money{}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			order, err := domain.NewOrder(testCase.orderID, testCase.customerID, testCase.total)

			if !errors.Is(err, domain.ErrInvalidOrder) {
				t.Fatalf("NewOrder() error = %v, want %v", err, domain.ErrInvalidOrder)
			}
			if order != (domain.Order{}) {
				t.Fatalf("NewOrder() 返回了部分构造的订单 %+v，want 零值", order)
			}
		})
	}
}

// Test_NewCustomerID_RejectsBlank 验证客户编号不接受空字符串与仅空白文本。
func Test_NewCustomerID_RejectsBlank(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"空字符串", ""},
		{"仅空白", "   "},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			id, err := domain.NewCustomerID(testCase.value)

			if !errors.Is(err, domain.ErrInvalidCustomerID) {
				t.Fatalf("NewCustomerID(%q) error = %v, want %v", testCase.value, err, domain.ErrInvalidCustomerID)
			}
			if id != (domain.CustomerID{}) {
				t.Fatalf("NewCustomerID(%q) = %+v，want 零值", testCase.value, id)
			}
		})
	}
}

// Test_NewMoney_RejectsInvalidInput 验证金额拒绝负数与空币种，且失败时返回零值金额。
func Test_NewMoney_RejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name     string
		cents    int64
		currency string
	}{
		{"金额为负数", -1, testCurrency},
		{"币种为空", 100, ""},
		{"币种仅空白", 100, "  "},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			money, err := domain.NewMoney(testCase.cents, testCase.currency)

			if !errors.Is(err, domain.ErrInvalidMoney) {
				t.Fatalf("NewMoney(%d, %q) error = %v, want %v", testCase.cents, testCase.currency, err, domain.ErrInvalidMoney)
			}
			if money != (domain.Money{}) {
				t.Fatalf("NewMoney(%d, %q) = %+v，want 零值", testCase.cents, testCase.currency, money)
			}
		})
	}
}

// Test_NewCustomer_RejectsInvalidInput 验证客户创建拒绝空编号与未知等级，且失败时返回零值客户。
func Test_NewCustomer_RejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name    string
		id      domain.CustomerID
		tier    domain.CustomerTier
		wantErr error
	}{
		{"客户编号为空", domain.CustomerID{}, domain.Standard, domain.ErrInvalidCustomerID},
		{"客户等级未知", mustCustomerID(t, "customer-1"), "platinum", domain.ErrInvalidCustomerTier},
		{"客户等级为空", mustCustomerID(t, "customer-1"), "", domain.ErrInvalidCustomerTier},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			customer, err := domain.NewCustomer(testCase.id, testCase.tier)

			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("NewCustomer(%q) error = %v, want %v", testCase.tier, err, testCase.wantErr)
			}
			if customer != (domain.Customer{}) {
				t.Fatalf("NewCustomer(%q) 返回了部分构造的客户 %+v，want 零值", testCase.tier, customer)
			}
		})
	}
}

// Test_Ship_RejectsNonPendingOrder 验证只有待发货订单可以发货，拒绝时状态保持不变。
func Test_Ship_RejectsNonPendingOrder(t *testing.T) {
	cases := []struct {
		name       string
		prepare    func(t *testing.T) domain.Order
		wantStatus domain.OrderStatus
	}{
		{
			name: "已发货订单不能再次发货",
			prepare: func(t *testing.T) domain.Order {
				return mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, true)
			},
			wantStatus: domain.Shipped,
		},
		{
			name: "已取消订单不能发货",
			prepare: func(t *testing.T) domain.Order {
				policy := mustPolicy(t, shippedLimitCents, testCurrency)
				customer := mustCustomer(t, "customer-1", domain.Standard)
				order := mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false)
				return mustCancelledOrder(t, order, customer, policy)
			},
			wantStatus: domain.Cancelled,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			order := testCase.prepare(t)

			err := order.Ship()

			if !errors.Is(err, domain.ErrOrderNotPending) {
				t.Fatalf("Ship() error = %v, want %v", err, domain.ErrOrderNotPending)
			}
			if got := order.Status(); got != testCase.wantStatus {
				t.Fatalf("Ship() 后 Status() = %q, want %q", got, testCase.wantStatus)
			}
		})
	}
}

// Test_OrderAndCustomer_ExposeContractFields 验证聚合只读访问器返回构造时的契约字段。
func Test_OrderAndCustomer_ExposeContractFields(t *testing.T) {
	order := mustOrder(t, "order-1", "customer-1", 8_000, testCurrency, false)
	customer := mustCustomer(t, "customer-1", domain.Gold)

	if got := order.Total().Cents(); got != 8_000 {
		t.Fatalf("Total().Cents() = %d, want %d", got, 8_000)
	}
	if got := order.Total().Currency(); got != testCurrency {
		t.Fatalf("Total().Currency() = %q, want %q", got, testCurrency)
	}
	if got := customer.Tier(); got != domain.Gold {
		t.Fatalf("Tier() = %q, want %q", got, domain.Gold)
	}
}

// namedEvent 是测试用的最小领域事件，用于验证发布的未知事件分支。
type namedEvent struct {
	name string
}

// Name 返回事件名，满足 domain.Event 契约。
func (event namedEvent) Name() string { return event.name }

// Test_ConsolePublisher_Publish 验证发布器的输出契约与取消上下文拒绝分支。
func Test_ConsolePublisher_Publish(t *testing.T) {
	publisher := events.ConsolePublisher{}

	t.Run("已取消事件输出完整字段", func(t *testing.T) {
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

		output, publishErr := captureStdout(t, func() error {
			return publisher.Publish(context.Background(), event)
		})

		if publishErr != nil {
			t.Fatalf("Publish() error = %v, want nil", publishErr)
		}
		for _, want := range []string{"order.cancelled", "order-1", "customer-1", "8000", testCurrency} {
			if !strings.Contains(output, want) {
				t.Fatalf("Publish() 输出 = %q，缺少 %q", output, want)
			}
		}
	})

	t.Run("未知事件类型输出事件名", func(t *testing.T) {
		output, publishErr := captureStdout(t, func() error {
			return publisher.Publish(context.Background(), namedEvent{name: "order.reviewed"})
		})

		if publishErr != nil {
			t.Fatalf("Publish() error = %v, want nil", publishErr)
		}
		if !strings.Contains(output, "order.reviewed") {
			t.Fatalf("Publish() 输出 = %q，缺少事件名", output)
		}
	})

	t.Run("上下文已取消时拒绝发布且不输出", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		output, publishErr := captureStdout(t, func() error {
			return publisher.Publish(ctx, namedEvent{name: "order.reviewed"})
		})

		if !errors.Is(publishErr, context.Canceled) {
			t.Fatalf("Publish() error = %v, want %v", publishErr, context.Canceled)
		}
		if output != "" {
			t.Fatalf("Publish() 输出 = %q，want 空输出", output)
		}
	})
}

// captureStdout 捕获 fn 执行期间写入标准输出的内容。
//
// 入参 t 用于报告失败，fn 为待执行并返回错误的函数；返回捕获的输出与 fn 的错误。
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()

	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败：%v", err)
	}
	os.Stdout = writer
	defer func() { os.Stdout = original }()

	callErr := fn()
	if err := writer.Close(); err != nil {
		t.Fatalf("关闭写入端失败：%v", err)
	}
	data, readErr := io.ReadAll(reader)
	if readErr != nil {
		t.Fatalf("读取输出失败：%v", readErr)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("关闭读取端失败：%v", err)
	}
	return string(data), callErr
}
