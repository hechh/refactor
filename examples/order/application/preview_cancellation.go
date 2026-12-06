package application

import (
	"context"
	"fmt"

	"example.com/ddd/layering/domain"
)

// PreviewCancellationReq 是入口层交给预检用例的请求数据。
type PreviewCancellationReq struct {
	OrderID string
}

// PreviewCancellationRsp 是预检结果；拒绝时返回零值。
type PreviewCancellationRsp struct {
	OrderID     string
	Cancellable bool
}

// PreviewCancellation 只读地判断订单当前能否取消：不写库、不发事件、不改状态。
type PreviewCancellation struct {
	orders    domain.OrderRepository
	customers domain.CustomerRepository
	policy    domain.CancellationPolicy
}

// NewPreviewCancellation 通过构造参数显式注入预检所需依赖。
func NewPreviewCancellation(
	orders domain.OrderRepository,
	customers domain.CustomerRepository,
	policy domain.CancellationPolicy,
) *PreviewCancellation {
	return &PreviewCancellation{
		orders:    orders,
		customers: customers,
		policy:    policy,
	}
}

// Execute 加载订单与客户并返回当前是否可取消。
// 失败时返回零值结果与包装后的错误，调用方可用 errors.Is 判断哨兵。
func (useCase *PreviewCancellation) Execute(ctx context.Context, req PreviewCancellationReq) (PreviewCancellationRsp, error) {
	orderID, err := domain.NewOrderID(req.OrderID)
	if err != nil {
		return PreviewCancellationRsp{}, fmt.Errorf("解析取消预检请求: %w", err)
	}

	order, err := useCase.orders.Get(ctx, orderID)
	if err != nil {
		return PreviewCancellationRsp{}, fmt.Errorf("加载订单: %w", err)
	}

	customer, err := useCase.customers.Get(ctx, order.CustomerID())
	if err != nil {
		return PreviewCancellationRsp{}, fmt.Errorf("加载客户: %w", err)
	}

	if _, err := useCase.policy.Approve(order, customer); err != nil {
		return PreviewCancellationRsp{}, fmt.Errorf("判断取消资格: %w", err)
	}

	return PreviewCancellationRsp{
		OrderID:     order.ID().String(),
		Cancellable: true,
	}, nil
}
