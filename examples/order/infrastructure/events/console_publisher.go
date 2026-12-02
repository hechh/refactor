package events

import (
	"context"
	"fmt"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
)

// ConsolePublisher 将领域事件写到控制台，不提供可靠投递。
type ConsolePublisher struct{}

var _ application.EventPublisher = ConsolePublisher{}

func (ConsolePublisher) Publish(ctx context.Context, event domain.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	switch value := event.(type) {
	case domain.OrderCancelled:
		fmt.Printf(
			"发布事件 %s：订单=%s，客户=%s，金额=%d %s\n",
			value.Name(),
			value.OrderID().String(),
			value.CustomerID().String(),
			value.Amount().Cents(),
			value.Amount().Currency(),
		)
	default:
		fmt.Printf("发布事件 %s\n", event.Name())
	}
	return nil
}
