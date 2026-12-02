package domain

import "errors"

var (
	ErrInvalidOrder                = errors.New("订单必须包含客户和大于零的金额")
	ErrOrderAlreadyCancelled       = errors.New("订单已经取消")
	ErrOrderNotPending             = errors.New("只有待发货订单可以发货")
	ErrInvalidCancellationApproval = errors.New("取消批准与订单当前状态不匹配")
)

// OrderStatus 表示订单生命周期中的业务状态。
type OrderStatus string

const (
	Pending   OrderStatus = "pending"
	Shipped   OrderStatus = "shipped"
	Cancelled OrderStatus = "cancelled"
)

// Order 是订单聚合根，是订单状态的唯一修改入口。
// 它守护的不变量是：订单只能按合法路径变更，并且取消必须持有匹配当前状态的领域批准。
type Order struct {
	id         OrderID
	customerID CustomerID
	total      Money
	status     OrderStatus
}

// NewOrder 创建待发货订单，拒绝缺少客户或金额不大于零的订单。
func NewOrder(id OrderID, customerID CustomerID, total Money) (Order, error) {
	if id.value == "" || customerID.value == "" || total.cents <= 0 || total.currency == "" {
		return Order{}, ErrInvalidOrder
	}
	return Order{
		id:         id,
		customerID: customerID,
		total:      total,
		status:     Pending,
	}, nil
}

func (order Order) ID() OrderID            { return order.id }
func (order Order) CustomerID() CustomerID { return order.customerID }
func (order Order) Total() Money           { return order.total }
func (order Order) Status() OrderStatus    { return order.status }

// Ship 由聚合根守护“只有待发货订单可以发货”的状态不变量。
func (order *Order) Ship() error {
	if order.status != Pending {
		return ErrOrderNotPending
	}
	order.status = Shipped
	return nil
}

// Cancel 校验领域服务签发的批准，然后改变状态并产生领域事件。
// 批准中保存了决策时的订单快照，状态或金额变化都会让旧批准失效。
func (order *Order) Cancel(approval CancellationApproval) (OrderCancelled, error) {
	if order.status == Cancelled {
		return OrderCancelled{}, ErrOrderAlreadyCancelled
	}
	if approval != order.cancellationSnapshot() {
		return OrderCancelled{}, ErrInvalidCancellationApproval
	}

	order.status = Cancelled
	return newOrderCancelled(*order), nil
}

// CancellationApproval 绑定取消政策签发时的订单快照；外部调用方不能填写快照字段。
type CancellationApproval struct {
	orderID    OrderID
	customerID CustomerID
	status     OrderStatus
	total      Money
}

func (order Order) cancellationSnapshot() CancellationApproval {
	return CancellationApproval{
		orderID:    order.id,
		customerID: order.customerID,
		status:     order.status,
		total:      order.total,
	}
}
