package events

import (
	"context"
	"fmt"

	"example.com/ddd/layering/application"
	"example.com/ddd/layering/domain"
)

// ConsolePublisher 是事件发布端口的演示实现。
// 真实项目可以在这里接入 Outbox 或消息队列，而不修改应用层和领域层。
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
