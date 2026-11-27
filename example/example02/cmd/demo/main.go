package main

import (
	"errors"
	"fmt"
	"log"

	"example.com/ddd/example02/domain"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// run 演示外部代码只能通过购物车聚合根修改内部条目。
func run() error {
	cart, err := domain.NewCart("cart-001")
	if err != nil {
		return err
	}
	book, err := domain.NewProductID("book-001")
	if err != nil {
		return err
	}
	pen, err := domain.NewProductID("pen-001")
	if err != nil {
		return err
	}

	// 连续添加相同商品时，聚合根负责合并数量并同步总件数。
	for _, command := range []struct {
		productID domain.ProductID
		quantity  int
	}{
		{productID: book, quantity: 2},
		{productID: book, quantity: 1},
		{productID: pen, quantity: 3},
	} {
		if err := cart.AddItem(command.productID, command.quantity); err != nil {
			return err
		}
	}
	printCart(cart)

	// 当前已有 6 件，再加 5 件会超过上限；聚合拒绝后状态保持不变。
	if err := cart.AddItem(pen, 5); !errors.Is(err, domain.ErrCartCapacityExceeded) {
		return fmt.Errorf("预期容量错误，实际得到: %w", err)
	} else {
		fmt.Printf("添加被拒绝: %v\n", err)
	}
	printCart(cart)
	return nil
}

// printCart 通过只读查询展示购物车，不接触聚合内部实体。
func printCart(cart *domain.Cart) {
	fmt.Printf("购物车 %s，总件数: %d\n", cart.ID(), cart.TotalQuantity())
	for _, item := range cart.Items() {
		fmt.Printf("- 商品 %s，数量: %d\n", item.ProductID(), item.Quantity())
	}
}
