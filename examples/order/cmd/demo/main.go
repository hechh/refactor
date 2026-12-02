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

type demoScenario struct {
	orderID    string
	customerID string
	tier       domain.CustomerTier
	shipped    bool
}

// run 是组合根：创建具体基础设施、构造领域服务并装配应用用例。
func run() error {
	const currency = "CNY"
	ctx := context.Background()
	orders := memory.NewOrderRepository()
	customers := memory.NewCustomerRepository()
	publisher := events.ConsolePublisher{}

	limit, err := domain.NewMoney(10_000, currency)
	if err != nil {
		return err
	}
	policy, err := domain.NewCancellationPolicy(limit)
	if err != nil {
		return err
	}
	cancelOrder := application.NewCancelOrder(orders, customers, policy, publisher)

	total, err := domain.NewMoney(8_000, currency)
	if err != nil {
		return err
	}
	scenarios := []demoScenario{
		{orderID: "order-pending", customerID: "customer-standard-1", tier: domain.Standard},
		{orderID: "order-gold", customerID: "customer-gold", tier: domain.Gold, shipped: true},
		{orderID: "order-standard", customerID: "customer-standard-2", tier: domain.Standard, shipped: true},
	}

	for _, scenario := range scenarios {
		if err := seedScenario(ctx, orders, customers, scenario, total); err != nil {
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
	scenario demoScenario,
	total domain.Money,
) error {
	orderID, err := domain.NewOrderID(scenario.orderID)
	if err != nil {
		return err
	}
	customerID, err := domain.NewCustomerID(scenario.customerID)
	if err != nil {
		return err
	}
	customer, err := domain.NewCustomer(customerID, scenario.tier)
	if err != nil {
		return err
	}
	order, err := domain.NewOrder(orderID, customerID, total)
	if err != nil {
		return err
	}
	if scenario.shipped {
		if err := order.Ship(); err != nil {
			return err
		}
	}
	if err := customers.Save(ctx, customer); err != nil {
		return err
	}
	return orders.Save(ctx, order)
}
