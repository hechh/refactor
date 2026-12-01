package domain

import "errors"

var (
	ErrOrderCustomerMismatch    = errors.New("订单不属于当前客户")
	ErrCancellationNotAllowed   = errors.New("当前客户等级或订单状态不允许取消")
	ErrInvalidCancellationLimit = errors.New("已发货订单取消上限必须大于零")
)

// CancellationPolicy 是跨订单和客户两个聚合的纯领域服务。
// 它只根据传入的领域状态做决定，不读取仓储、不修改聚合、不发送消息。
type CancellationPolicy struct {
	shippedOrderLimit Money
}

// NewCancellationPolicy 创建取消政策；上限本身也是 Money 值对象。
func NewCancellationPolicy(shippedOrderLimit Money) (CancellationPolicy, error) {
	if shippedOrderLimit.cents <= 0 || shippedOrderLimit.currency == "" {
		return CancellationPolicy{}, ErrInvalidCancellationLimit
	}
	return CancellationPolicy{shippedOrderLimit: shippedOrderLimit}, nil
}

// Approve 综合订单和客户两个聚合签发取消批准。
// 待发货订单允许取消；已发货订单只有金牌客户且金额不超过上限时允许取消。
func (policy CancellationPolicy) Approve(order Order, customer Customer) (CancellationApproval, error) {
	if order.customerID != customer.id {
		return CancellationApproval{}, ErrOrderCustomerMismatch
	}

	switch order.status {
	case Pending:
		return newCancellationApproval(order), nil
	case Shipped:
		withinLimit, err := order.total.LessThanOrEqual(policy.shippedOrderLimit)
		if err != nil {
			return CancellationApproval{}, err
		}
		if customer.tier != Gold || !withinLimit {
			return CancellationApproval{}, ErrCancellationNotAllowed
		}
		return newCancellationApproval(order), nil
	default:
		return CancellationApproval{}, ErrCancellationNotAllowed
	}
}

// CancellationApproval 是领域服务的决策结果。
// 字段不导出，应用层不能自行伪造一个有效批准。
type CancellationApproval struct {
	orderID    OrderID
	customerID CustomerID
	status     OrderStatus
	total      Money
}

func newCancellationApproval(order Order) CancellationApproval {
	return CancellationApproval{
		orderID:    order.id,
		customerID: order.customerID,
		status:     order.status,
		total:      order.total,
	}
}

func (approval CancellationApproval) matches(order Order) bool {
	return approval.orderID == order.id &&
		approval.customerID == order.customerID &&
		approval.status == order.status &&
		approval.total == order.total
}
