package domain

import "errors"

const MaxTotalQuantity = 10

var (
	ErrInvalidCartID        = errors.New("购物车编号不能为空")
	ErrInvalidProductID     = errors.New("商品编号不能为空")
	ErrInvalidQuantity      = errors.New("商品数量必须大于零")
	ErrCartCapacityExceeded = errors.New("购物车商品总数不能超过 10")
	ErrItemNotFound         = errors.New("购物车中不存在该商品")
)

// ProductID 是商品聚合的标识。
// 购物车只保存商品 ID，不持有另一个商品聚合对象。
type ProductID struct {
	value string
}

// NewProductID 创建合法的商品标识。
func NewProductID(value string) (ProductID, error) {
	if value == "" {
		return ProductID{}, ErrInvalidProductID
	}
	return ProductID{value: value}, nil
}

// String 返回商品标识的文本表示。
func (id ProductID) String() string {
	return id.value
}

// cartItem 是购物车聚合内部的非根实体，包外无法直接获取或修改它。
type cartItem struct {
	productID ProductID
	quantity  int
}

// ItemSnapshot 是购物车条目的只读快照。
// 快照与聚合内部状态相互隔离，修改返回的切片不会改变购物车。
type ItemSnapshot struct {
	productID ProductID
	quantity  int
}

// ProductID 返回快照中的商品标识。
func (item ItemSnapshot) ProductID() ProductID {
	return item.productID
}

// Quantity 返回快照中的商品数量。
func (item ItemSnapshot) Quantity() int {
	return item.quantity
}

// Cart 是购物车聚合根，也是外部修改购物车的唯一入口。
// items 与 totalQuantity 必须始终保持一致，并且总件数不得超过上限。
type Cart struct {
	id            string
	items         []cartItem
	totalQuantity int
}

// NewCart 创建一个空购物车。
func NewCart(id string) (*Cart, error) {
	if id == "" {
		return nil, ErrInvalidCartID
	}
	return &Cart{id: id}, nil
}

// ID 返回购物车聚合根的标识。
func (cart *Cart) ID() string {
	return cart.id
}

// AddItem 向购物车添加商品。
// 相同商品会累加数量；若添加后超过总件数上限，则拒绝操作且状态保持不变。
func (cart *Cart) AddItem(productID ProductID, quantity int) error {
	if productID.value == "" {
		return ErrInvalidProductID
	}
	if quantity <= 0 {
		return ErrInvalidQuantity
	}
	if cart.totalQuantity+quantity > MaxTotalQuantity {
		return ErrCartCapacityExceeded
	}

	for index := range cart.items {
		if cart.items[index].productID == productID {
			cart.items[index].quantity += quantity
			cart.totalQuantity += quantity
			return nil
		}
	}

	cart.items = append(cart.items, cartItem{productID: productID, quantity: quantity})
	cart.totalQuantity += quantity
	return nil
}

// RemoveItem 从购物车移除指定商品，并同步更新总件数。
func (cart *Cart) RemoveItem(productID ProductID) error {
	for index, item := range cart.items {
		if item.productID != productID {
			continue
		}

		cart.totalQuantity -= item.quantity
		cart.items = append(cart.items[:index], cart.items[index+1:]...)
		return nil
	}
	return ErrItemNotFound
}

// TotalQuantity 返回购物车内所有商品的总件数。
func (cart *Cart) TotalQuantity() int {
	return cart.totalQuantity
}

// Items 返回内部条目的只读快照，而不是内部实体或内部切片。
func (cart *Cart) Items() []ItemSnapshot {
	items := make([]ItemSnapshot, len(cart.items))
	for index, item := range cart.items {
		items[index] = ItemSnapshot{
			productID: item.productID,
			quantity:  item.quantity,
		}
	}
	return items
}
