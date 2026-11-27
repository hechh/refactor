package domain_test

import (
	"errors"
	"testing"

	"example.com/ddd/example02/domain"
)

func mustProductID(t *testing.T, value string) domain.ProductID {
	t.Helper()
	id, err := domain.NewProductID(value)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCartMaintainsQuantityInvariant(t *testing.T) {
	cart, err := domain.NewCart("cart-001")
	if err != nil {
		t.Fatal(err)
	}
	book := mustProductID(t, "book-001")
	pen := mustProductID(t, "pen-001")

	if err := cart.AddItem(book, 2); err != nil {
		t.Fatal(err)
	}
	if err := cart.AddItem(book, 1); err != nil {
		t.Fatal(err)
	}
	if err := cart.AddItem(pen, 3); err != nil {
		t.Fatal(err)
	}

	if cart.TotalQuantity() != 6 {
		t.Fatalf("TotalQuantity() = %d, want 6", cart.TotalQuantity())
	}
	items := cart.Items()
	if len(items) != 2 || items[0].Quantity() != 3 || items[1].Quantity() != 3 {
		t.Fatalf("Items() = %#v, want two items with quantity 3", items)
	}

	if err := cart.RemoveItem(book); err != nil {
		t.Fatal(err)
	}
	if cart.TotalQuantity() != 3 || len(cart.Items()) != 1 {
		t.Fatalf("state after removal: total=%d items=%d", cart.TotalQuantity(), len(cart.Items()))
	}
}

func TestCartRejectsCapacityViolationWithoutChangingState(t *testing.T) {
	cart, err := domain.NewCart("cart-001")
	if err != nil {
		t.Fatal(err)
	}
	book := mustProductID(t, "book-001")
	pen := mustProductID(t, "pen-001")
	if err := cart.AddItem(book, 6); err != nil {
		t.Fatal(err)
	}

	err = cart.AddItem(pen, 5)
	if !errors.Is(err, domain.ErrCartCapacityExceeded) {
		t.Fatalf("AddItem() error = %v, want %v", err, domain.ErrCartCapacityExceeded)
	}
	if cart.TotalQuantity() != 6 || len(cart.Items()) != 1 {
		t.Fatalf("rejected operation changed state: total=%d items=%d", cart.TotalQuantity(), len(cart.Items()))
	}
}

func TestItemsReturnsIndependentSnapshot(t *testing.T) {
	cart, err := domain.NewCart("cart-001")
	if err != nil {
		t.Fatal(err)
	}
	book := mustProductID(t, "book-001")
	if err := cart.AddItem(book, 2); err != nil {
		t.Fatal(err)
	}

	snapshot := cart.Items()
	if err := cart.AddItem(book, 1); err != nil {
		t.Fatal(err)
	}
	if snapshot[0].Quantity() != 2 {
		t.Fatalf("old snapshot changed to %d, want 2", snapshot[0].Quantity())
	}

	snapshot[0] = domain.ItemSnapshot{}
	current := cart.Items()
	if current[0].ProductID() != book || current[0].Quantity() != 3 {
		t.Fatal("changing returned slice changed aggregate state")
	}
}

func TestCartRejectsInvalidOperations(t *testing.T) {
	if _, err := domain.NewCart(""); !errors.Is(err, domain.ErrInvalidCartID) {
		t.Fatalf("NewCart() error = %v", err)
	}
	if _, err := domain.NewProductID(""); !errors.Is(err, domain.ErrInvalidProductID) {
		t.Fatalf("NewProductID() error = %v", err)
	}

	cart, err := domain.NewCart("cart-001")
	if err != nil {
		t.Fatal(err)
	}
	book := mustProductID(t, "book-001")
	if err := cart.AddItem(book, 0); !errors.Is(err, domain.ErrInvalidQuantity) {
		t.Fatalf("AddItem() error = %v", err)
	}
	if err := cart.RemoveItem(book); !errors.Is(err, domain.ErrItemNotFound) {
		t.Fatalf("RemoveItem() error = %v", err)
	}
	if cart.TotalQuantity() != 0 || len(cart.Items()) != 0 {
		t.Fatal("invalid operations changed aggregate state")
	}
}
