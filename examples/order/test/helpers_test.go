package order_test

import (
	"context"
	"testing"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
	"example.com/ddd/layering/infrastructure/memory"
)

const (
	// testCurrency 是测试统一使用的币种。
	testCurrency = "CNY"
	// shippedLimitCents 是已发货订单可取消的金额上限，单位为分，即 100 元。
	shippedLimitCents int64 = 10_000
)

// mustMoney 创建金额值对象，失败时终止测试。
func mustMoney(t *testing.T, cents int64, currency string) domain.Money {
	t.Helper()
	money, err := domain.NewMoney(cents, currency)
	if err != nil {
		t.Fatalf("NewMoney(%d, %q) error = %v, want nil", cents, currency, err)
	}
	return money
}

// mustOrderID 创建订单编号，失败时终止测试。
func mustOrderID(t *testing.T, value string) domain.OrderID {
	t.Helper()
	id, err := domain.NewOrderID(value)
	if err != nil {
		t.Fatalf("NewOrderID(%q) error = %v, want nil", value, err)
	}
	return id
}

// mustCustomerID 创建客户编号，失败时终止测试。
func mustCustomerID(t *testing.T, value string) domain.CustomerID {
	t.Helper()
	id, err := domain.NewCustomerID(value)
	if err != nil {
		t.Fatalf("NewCustomerID(%q) error = %v, want nil", value, err)
	}
	return id
}

// mustCustomer 创建客户聚合，失败时终止测试。
func mustCustomer(t *testing.T, id string, tier domain.CustomerTier) domain.Customer {
	t.Helper()
	customer, err := domain.NewCustomer(mustCustomerID(t, id), tier)
	if err != nil {
		t.Fatalf("NewCustomer(%q, %q) error = %v, want nil", id, tier, err)
	}
	return customer
}

// mustOrder 创建订单；shipped 为真时先发货，用于构造已发货场景。
func mustOrder(t *testing.T, orderID string, customerID string, cents int64, currency string, shipped bool) domain.Order {
	t.Helper()
	order, err := domain.NewOrder(mustOrderID(t, orderID), mustCustomerID(t, customerID), mustMoney(t, cents, currency))
	if err != nil {
		t.Fatalf("NewOrder(%q, %q, %d) error = %v, want nil", orderID, customerID, cents, err)
	}
	if shipped {
		if err := order.Ship(); err != nil {
			t.Fatalf("Ship() error = %v, want nil", err)
		}
	}
	return order
}

// mustPolicy 创建取消政策，失败时终止测试。
func mustPolicy(t *testing.T, cents int64, currency string) domain.CancellationPolicy {
	t.Helper()
	policy, err := domain.NewCancellationPolicy(mustMoney(t, cents, currency))
	if err != nil {
		t.Fatalf("NewCancellationPolicy(%d) error = %v, want nil", cents, err)
	}
	return policy
}

// mustCancelledOrder 签发批准并完成一次取消，返回已取消的订单快照。
func mustCancelledOrder(t *testing.T, order domain.Order, customer domain.Customer, policy domain.CancellationPolicy) domain.Order {
	t.Helper()
	approval, err := policy.Approve(order, customer)
	if err != nil {
		t.Fatalf("Approve() error = %v, want nil", err)
	}
	if _, err := order.Cancel(approval); err != nil {
		t.Fatalf("Cancel() error = %v, want nil", err)
	}
	return order
}

// recordingOrderRepository 包装真实内存仓储，只记录保存尝试并支持注入保存错误。
type recordingOrderRepository struct {
	*memory.OrderRepository
	saveErr   error
	saveCalls int
	trace     *[]string
}

func (repository *recordingOrderRepository) Save(ctx context.Context, order domain.Order) error {
	repository.saveCalls++
	*repository.trace = append(*repository.trace, "save")
	if repository.saveErr != nil {
		return repository.saveErr
	}
	return repository.OrderRepository.Save(ctx, order)
}

// recordingPublisher 记录已发布事件，并提供保存与发布的先后顺序记录。
type recordingPublisher struct {
	events     []domain.Event
	publishErr error
	calls      int
	trace      *[]string
}

func (publisher *recordingPublisher) Publish(ctx context.Context, event domain.Event) error {
	publisher.calls++
	*publisher.trace = append(*publisher.trace, "publish")
	if err := ctx.Err(); err != nil {
		return err
	}
	if publisher.publishErr != nil {
		return publisher.publishErr
	}
	publisher.events = append(publisher.events, event)
	return nil
}

type cancelCase struct {
	t         *testing.T
	orders    *recordingOrderRepository
	customers *memory.CustomerRepository
	publisher *recordingPublisher
	policy    domain.CancellationPolicy
	useCase   *application.CancelOrder
	trace     []string
}

func newCancelCase(t *testing.T) *cancelCase {
	t.Helper()
	cancel := &cancelCase{
		t:         t,
		customers: memory.NewCustomerRepository(),
		policy:    mustPolicy(t, shippedLimitCents, testCurrency),
	}
	cancel.publisher = &recordingPublisher{trace: &cancel.trace}
	cancel.orders = &recordingOrderRepository{OrderRepository: memory.NewOrderRepository(), trace: &cancel.trace}
	cancel.useCase = application.NewCancelOrder(cancel.orders, cancel.customers, cancel.policy, cancel.publisher)
	return cancel
}

// 预置订单时绕过记录层，不计入取消用例的保存次数。
func (cancel *cancelCase) putOrder(order domain.Order) {
	cancel.t.Helper()
	if err := cancel.orders.OrderRepository.Save(context.Background(), order); err != nil {
		cancel.t.Fatalf("预置订单失败：%v", err)
	}
}

func (cancel *cancelCase) putCustomer(customer domain.Customer) {
	cancel.t.Helper()
	if err := cancel.customers.Save(context.Background(), customer); err != nil {
		cancel.t.Fatalf("预置客户失败：%v", err)
	}
}

func (cancel *cancelCase) execute(orderID string) (application.CancelOrderRsp, error) {
	return cancel.useCase.Execute(context.Background(), application.CancelOrderReq{OrderID: orderID})
}

func (cancel *cancelCase) storedOrder(orderID string) domain.Order {
	cancel.t.Helper()
	order, err := cancel.orders.Get(context.Background(), mustOrderID(cancel.t, orderID))
	if err != nil {
		cancel.t.Fatalf("读取订单失败：%v", err)
	}
	return order
}
