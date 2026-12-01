package domain

import (
	"context"
	"errors"
)

var (
	ErrOrderNotFound    = errors.New("订单不存在")
	ErrCustomerNotFound = errors.New("客户不存在")
)

// OrderRepository 定义订单聚合所需的最小持久化契约。
type OrderRepository interface {
	Get(ctx context.Context, id OrderID) (Order, error)
	Save(ctx context.Context, order Order) error
}

// CustomerRepository 只提供取消用例实际需要的客户读取能力。
type CustomerRepository interface {
	Get(ctx context.Context, id CustomerID) (Customer, error)
}
