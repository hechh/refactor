package example02_test

import (
	"reflect"
	"testing"

	"example.com/ddd/example02/domain"
)

// TestCartDoesNotExposeMutableFields 防止聚合根以后新增可由外部直接修改的公开字段。
func TestCartDoesNotExposeMutableFields(t *testing.T) {
	typeOfCart := reflect.TypeOf(domain.Cart{})
	for index := 0; index < typeOfCart.NumField(); index++ {
		field := typeOfCart.Field(index)
		if field.IsExported() {
			t.Errorf("Cart.%s 是公开字段，外部可以绕过聚合根方法修改状态", field.Name)
		}
	}
}
