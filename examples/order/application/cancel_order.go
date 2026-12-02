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

// Execute 先完成领域决策，再保存订单并发布取消事件。
func (useCase *CancelOrder) Execute(ctx context.Context, req CancelOrderReq) (CancelOrderRsp, error) {
	orderID, err := domain.NewOrderID(req.OrderID)
	if err != nil {
		return CancelOrderRsp{}, fmt.Errorf("解析取消订单请求: %w", err)
	}
	order, event, err := useCase.prepareCancellation(ctx, orderID)
	if err != nil {
		return CancelOrderRsp{}, err
	}

	if err := useCase.orders.Save(ctx, order); err != nil {
		return CancelOrderRsp{}, fmt.Errorf("保存订单: %w", err)
	}
	// 演示简化：保存与发布不在同一事务内，发布失败只返回错误，订单仍为已取消且事件丢失。
	// 生产环境的可靠投递（Outbox、幂等与补偿对账）见 .agents/rules/domain-driven-design.md 的领域事件规则。
	if err := useCase.events.Publish(ctx, event); err != nil {
		return CancelOrderRsp{}, fmt.Errorf("发布订单取消事件: %w", err)
	}

	return CancelOrderRsp{
		OrderID: order.ID().String(),
		Status:  string(order.Status()),
	}, nil
}

// prepareCancellation 加载领域事实并修改订单副本，不保存订单或发布事件。
func (useCase *CancelOrder) prepareCancellation(ctx context.Context, orderID domain.OrderID) (domain.Order, domain.OrderCancelled, error) {
	order, err := useCase.orders.Get(ctx, orderID)
	if err != nil {
		return domain.Order{}, domain.OrderCancelled{}, fmt.Errorf("加载订单: %w", err)
	}
	customer, err := useCase.customers.Get(ctx, order.CustomerID())
	if err != nil {
		return domain.Order{}, domain.OrderCancelled{}, fmt.Errorf("加载客户: %w", err)
	}
	approval, err := useCase.policy.Approve(order, customer)
	if err != nil {
		return domain.Order{}, domain.OrderCancelled{}, fmt.Errorf("判断取消资格: %w", err)
	}
	event, err := order.Cancel(approval)
	if err != nil {
		return domain.Order{}, domain.OrderCancelled{}, fmt.Errorf("取消订单: %w", err)
	}
	return order, event, nil
}
