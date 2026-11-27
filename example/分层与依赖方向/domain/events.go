package domain

// Event 是应用层发布领域事件所依赖的最小契约。
type Event interface {
	Name() string
}

// OrderCancelled 表示订单已经完成取消，而不是“准备取消”。
type OrderCancelled struct {
	orderID    OrderID
	customerID CustomerID
	amount     Money
}

func newOrderCancelled(order Order) OrderCancelled {
	return OrderCancelled{
		orderID:    order.id,
		customerID: order.customerID,
		amount:     order.total,
	}
}

func (OrderCancelled) Name() string                 { return "order.cancelled" }
func (event OrderCancelled) OrderID() OrderID       { return event.orderID }
func (event OrderCancelled) CustomerID() CustomerID { return event.customerID }
func (event OrderCancelled) Amount() Money          { return event.amount }
