package application

import (
	"context"
	"fmt"

	"example.com/ddd/layering/domain"
)

// EventPublisher 是取消用例发送领域事件所需的应用层端口。
// 应用层定义需要什么，基础设施层提供具体实现。
type EventPublisher interface {
	Publish(ctx context.Context, event domain.Event) error
}

// CancelOrderReq 是入口层交给应用层的请求数据。
type CancelOrderReq struct {
	OrderID string
}

// CancelOrderRsp 是应用用例返回给入口层的响应数据。
type CancelOrderRsp struct {
	OrderID string
	Status  string
}

// CancelOrder 编排取消订单用例，不包含客户等级、金额上限等业务判断。
type CancelOrder struct {
	orders    domain.OrderRepository
	customers domain.CustomerRepository
	policy    domain.CancellationPolicy
	events    EventPublisher
}

// NewCancelOrder 通过构造参数显式注入用例所需依赖。
func NewCancelOrder(
	orders domain.OrderRepository,
	customers domain.CustomerRepository,
	policy domain.CancellationPolicy,
	events EventPublisher,
) *CancelOrder {
	return &CancelOrder{
		orders:    orders,
		customers: customers,
		policy:    policy,
		events:    events,
	}
}

// Execute 按固定顺序完成一次取消订单用例：
// 接收请求 → 加载聚合 → 调用领域对象 → 保存 → 发布事件 → 返回结果。
func (useCase *CancelOrder) Execute(ctx context.Context, req CancelOrderReq) (CancelOrderRsp, error) {
	// 1. 接收并转换请求：基础字符串在应用边界转换为领域值对象。
	orderID, err := domain.NewOrderID(req.OrderID)
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("解析取消订单请求: %w", err)
	}

	// 2. 加载聚合：先加载订单，再通过订单保存的 CustomerID 加载客户。
	order, err := useCase.orders.Get(ctx, orderID)
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("加载订单: %w", err)
	}
	customer, err := useCase.customers.Get(ctx, order.CustomerID())
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("加载客户: %w", err)
	}

	// 3. 调用领域：领域服务处理跨聚合纯规则，聚合根守护状态不变量。
	approval, err := useCase.policy.Approve(order, customer)
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("判断取消资格: %w", err)
	}
	event, err := order.Cancel(approval)
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("取消订单: %w", err)
	}

	// 4. 保存：只有领域操作成功后才持久化聚合的新状态。
	if err := useCase.orders.Save(ctx, order); err != nil {
		return CancelOrderRsp{}, fmt.Errorf("保存订单: %w", err)
	}

	// 5. 发布事件：领域层只产生事件，具体发布方式由基础设施实现。
	// 本示例用内存仓储，省略了事务；真实实现应在保存聚合的同一事务里写入 Outbox，
	// 提交后再投递，否则会出现「订单已取消、事件没发出」或幽灵事件。
	if err := useCase.events.Publish(ctx, event); err != nil {
		return CancelOrderRsp{}, fmt.Errorf("发布订单取消事件: %w", err)
	}

	// 6. 返回结果：应用层将领域结果转换成入口层需要的数据。
	return CancelOrderRsp{
		OrderID: order.ID().String(),
		Status:  string(order.Status()),
	}, nil
}
