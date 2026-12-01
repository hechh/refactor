package domain

import "errors"

var ErrInvalidCustomerTier = errors.New("无效的客户等级")

// CustomerTier 表示会影响取消资格的客户等级。
type CustomerTier string

const (
	Standard CustomerTier = "standard"
	Gold     CustomerTier = "gold"
)

// Customer 是客户聚合根。本案例只保留跨聚合规则需要的最小状态。
type Customer struct {
	id   CustomerID
	tier CustomerTier
}

// NewCustomer 创建客户聚合并保护客户等级约束。
func NewCustomer(id CustomerID, tier CustomerTier) (Customer, error) {
	if id.value == "" {
		return Customer{}, ErrInvalidCustomerID
	}
	if tier != Standard && tier != Gold {
		return Customer{}, ErrInvalidCustomerTier
	}
	return Customer{id: id, tier: tier}, nil
}

func (customer Customer) ID() CustomerID     { return customer.id }
func (customer Customer) Tier() CustomerTier { return customer.tier }
