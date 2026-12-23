package session

import (
	"testing"

	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/enchantment"
	"github.com/df-mc/dragonfly/server/item/inventory"
)

func TestDisenchantedBookStacksAfterAnvil(t *testing.T) {
	book := item.NewStack(item.EnchantedBook{}, 1).
		WithEnchantments(item.NewEnchantment(enchantment.Sharpness, 2)).WithAnvilCost(1)
	result := stripPossibleEnchantments(book)
	if result.AnvilCost() != 0 {
		t.Fatalf("anvil cost = %v, want 0", result.AnvilCost())
	}
	inv := inventory.New(1, nil)
	_ = inv.SetItem(0, item.NewStack(item.Book{}, 63))
	if n, err := inv.AddItem(result); n != 1 || err != nil {
		t.Fatalf("adding disenchanted book: added %v, error %v", n, err)
	}
	stack, _ := inv.Item(0)
	if stack.Count() != 64 {
		t.Fatalf("book count = %v, want 64", stack.Count())
	}
}

func TestGrindstoneKeepsCursesAndBookDetails(t *testing.T) {
	book := item.NewStack(item.EnchantedBook{}, 1).
		WithEnchantments(item.NewEnchantment(enchantment.Sharpness, 2), item.NewEnchantment(enchantment.CurseOfVanishing, 1)).
		WithAnvilCost(3).WithCustomName("cursed book").WithLore("keep me")
	want := book.WithoutEnchantments(enchantment.Sharpness).WithAnvilCost(0)
	got := stripPossibleEnchantments(book)
	if !got.Comparable(want) || got.Count() != want.Count() {
		t.Fatalf("grinding changed fields other than removable enchantments and anvil cost: %v", got)
	}
}
