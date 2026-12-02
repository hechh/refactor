package order_test

import (
	"context"
	"testing"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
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

// recordingOrderRepository 是订单仓储的测试替身，记录写库次数以断言“拒绝时不写库”。
type recordingOrderRepository struct {
	orders    map[string]domain.Order
	saveErr   error
	saveCalls int
	trace     *[]string
}

func newRecordingOrderRepository(trace *[]string) *recordingOrderRepository {
	return &recordingOrderRepository{orders: make(map[string]domain.Order), trace: trace}
}

func (repository *recordingOrderRepository) Get(ctx context.Context, id domain.OrderID) (domain.Order, error) {
	if err := ctx.Err(); err != nil {
		return domain.Order{}, err
	}
	order, ok := repository.orders[id.String()]
	if !ok {
		return domain.Order{}, domain.ErrOrderNotFound
	}
	return order, nil
}

func (repository *recordingOrderRepository) Save(ctx context.Context, order domain.Order) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if repository.saveErr != nil {
		return repository.saveErr
	}
	repository.saveCalls++
	repository.orders[order.ID().String()] = order
	if repository.trace != nil {
		*repository.trace = append(*repository.trace, "save")
	}
	return nil
}

// recordingCustomerRepository 是客户仓储的测试替身。
type recordingCustomerRepository struct {
	customers map[string]domain.Customer
}

func newRecordingCustomerRepository() *recordingCustomerRepository {
	return &recordingCustomerRepository{customers: make(map[string]domain.Customer)}
}

func (repository *recordingCustomerRepository) Get(ctx context.Context, id domain.CustomerID) (domain.Customer, error) {
	if err := ctx.Err(); err != nil {
		return domain.Customer{}, err
	}
	customer, ok := repository.customers[id.String()]
	if !ok {
		return domain.Customer{}, domain.ErrCustomerNotFound
	}
	return customer, nil
}

// recordingPublisher 记录已发布事件，并提供保存与发布的先后顺序记录。
type recordingPublisher struct {
	events     []domain.Event
	publishErr error
	calls      int
	trace      *[]string
}

func (publisher *recordingPublisher) Publish(ctx context.Context, event domain.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if publisher.publishErr != nil {
		return publisher.publishErr
	}
	publisher.calls++
	publisher.events = append(publisher.events, event)
	if publisher.trace != nil {
		*publisher.trace = append(*publisher.trace, "publish")
	}
	return nil
}

// cancelCase 组装取消用例所需的内存仓储、取消政策与事件发布器。
type cancelCase struct {
	orders    *recordingOrderRepository
	customers *recordingCustomerRepository
	publisher *recordingPublisher
	policy    domain.CancellationPolicy
	useCase   *application.CancelOrder
	trace     []string
}

func newCancelCase(t *testing.T) *cancelCase {
	t.Helper()
	cancel := &cancelCase{
		customers: newRecordingCustomerRepository(),
		policy:    mustPolicy(t, shippedLimitCents, testCurrency),
		publisher: &recordingPublisher{},
	}
	cancel.publisher.trace = &cancel.trace
	cancel.orders = newRecordingOrderRepository(&cancel.trace)
	cancel.useCase = application.NewCancelOrder(cancel.orders, cancel.customers, cancel.policy, cancel.publisher)
	return cancel
}

// putOrder 直接预置订单快照，不经过仓储 Save，避免污染写库计数。
func (cancel *cancelCase) putOrder(order domain.Order) {
	cancel.orders.orders[order.ID().String()] = order
}

// putCustomer 直接预置客户快照。
func (cancel *cancelCase) putCustomer(customer domain.Customer) {
	cancel.customers.customers[customer.ID().String()] = customer
}

// execute 以给定订单编号调用取消用例。
func (cancel *cancelCase) execute(orderID string) (application.CancelOrderRsp, error) {
	return cancel.useCase.Execute(context.Background(), application.CancelOrderReq{OrderID: orderID})
}

// storedOrder 读取仓储中已存在的订单快照。
func (cancel *cancelCase) storedOrder(orderID string) domain.Order {
	return cancel.orders.orders[orderID]
}
