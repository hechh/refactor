package memory

import (
	"context"

	"example.com/ddd/layering/domain"
)

// OrderRepository 是领域仓储接口的内存实现，只负责数据存取。
type OrderRepository struct {
	orders map[domain.OrderID]domain.Order
}

var _ domain.OrderRepository = (*OrderRepository)(nil)

func NewOrderRepository() *OrderRepository {
	return &OrderRepository{orders: make(map[domain.OrderID]domain.Order)}
}

func (repository *OrderRepository) Get(ctx context.Context, id domain.OrderID) (domain.Order, error) {
	if err := ctx.Err(); err != nil {
		return domain.Order{}, err
	}
	order, ok := repository.orders[id]
	if !ok {
		return domain.Order{}, domain.ErrOrderNotFound
	}
	return order, nil
}

func (repository *OrderRepository) Save(ctx context.Context, order domain.Order) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repository.orders[order.ID()] = order
	return nil
}

// CustomerRepository 是客户聚合的内存只读仓储实现。
// Save 只用于组合根准备演示数据，不属于应用层依赖的领域接口。
type CustomerRepository struct {
	customers map[domain.CustomerID]domain.Customer
}

var _ domain.CustomerRepository = (*CustomerRepository)(nil)

func NewCustomerRepository() *CustomerRepository {
	return &CustomerRepository{customers: make(map[domain.CustomerID]domain.Customer)}
}

func (repository *CustomerRepository) Get(ctx context.Context, id domain.CustomerID) (domain.Customer, error) {
	if err := ctx.Err(); err != nil {
		return domain.Customer{}, err
	}
	customer, ok := repository.customers[id]
	if !ok {
		return domain.Customer{}, domain.ErrCustomerNotFound
	}
	return customer, nil
}

func (repository *CustomerRepository) Save(ctx context.Context, customer domain.Customer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repository.customers[customer.ID()] = customer
	return nil
}
