package main

import (
	"context"
	"fmt"
	"log"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
	"example.com/ddd/layering/infrastructure/events"
	"example.com/ddd/layering/infrastructure/memory"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// run 是组合根：创建具体基础设施、构造领域服务并装配应用用例。
func run() error {
	ctx := context.Background()
	orders := memory.NewOrderRepository()
	customers := memory.NewCustomerRepository()
	publisher := events.ConsolePublisher{}

	limit, err := domain.NewMoney(10_000, "CNY")
	if err != nil {
		return err
	}
	policy, err := domain.NewCancellationPolicy(limit)
	if err != nil {
		return err
	}
	cancelOrder := application.NewCancelOrder(orders, customers, policy, publisher)

	// 组合根准备三种场景：待发货普通客户、已发货金牌客户、已发货普通客户。
	scenarios := []struct {
		orderID    string
		customerID string
		tier       domain.CustomerTier
		shipped    bool
	}{
		{orderID: "order-pending", customerID: "customer-standard-1", tier: domain.Standard},
		{orderID: "order-gold", customerID: "customer-gold", tier: domain.Gold, shipped: true},
		{orderID: "order-standard", customerID: "customer-standard-2", tier: domain.Standard, shipped: true},
	}

	for _, scenario := range scenarios {
		if err := seedScenario(ctx, orders, customers, scenario.orderID, scenario.customerID, scenario.tier, scenario.shipped); err != nil {
			return err
		}
	}

	for _, scenario := range scenarios {
		rsp, err := cancelOrder.Execute(ctx, application.CancelOrderReq{OrderID: scenario.orderID})
		if err != nil {
			fmt.Printf("取消 %s 失败：%v\n", scenario.orderID, err)
			continue
		}
		fmt.Printf("取消 %s 成功：状态=%s\n", rsp.OrderID, rsp.Status)
	}
	return nil
}

// seedScenario 仅为命令行演示准备数据，不属于应用用例。
func seedScenario(
	ctx context.Context,
	orders *memory.OrderRepository,
	customers *memory.CustomerRepository,
	orderText string,
	customerText string,
	tier domain.CustomerTier,
	shipped bool,
) error {
	orderID, err := domain.NewOrderID(orderText)
	if err != nil {
		return err
	}
	customerID, err := domain.NewCustomerID(customerText)
	if err != nil {
		return err
	}
	total, err := domain.NewMoney(8_000, "CNY")
	if err != nil {
		return err
	}
	customer, err := domain.NewCustomer(customerID, tier)
	if err != nil {
		return err
	}
	order, err := domain.NewOrder(orderID, customerID, total)
	if err != nil {
		return err
	}
	if shipped {
		if err := order.Ship(); err != nil {
			return err
		}
	}
	if err := customers.Save(ctx, customer); err != nil {
		return err
	}
	return orders.Save(ctx, order)
}
