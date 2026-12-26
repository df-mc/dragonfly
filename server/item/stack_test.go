package item_test

import (
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/world"
)

// airWhenNamed is an item that turns into air when it is given a custom name.
type airWhenNamed struct{ item.Stick }

func (airWhenNamed) WithName(...any) world.Item { return block.Air{} }

// TestStackAir checks that a stack of air is empty however it was created or modified.
func TestStackAir(t *testing.T) {
	air := item.NewStack(block.Air{}, 5)
	if air.Count() != 0 {
		t.Errorf("expected stack of air to have a count of 0, got %v", air.Count())
	}
	for name, s := range map[string]item.Stack{
		"NewStack":       air,
		"Grow":           air.Grow(5),
		"WithCustomName": air.WithCustomName("air"),
		"WithName":       item.NewStack(airWhenNamed{}, 5).WithCustomName("air"),
		"WithValue":      air.WithValue("key", "value"),
		"WithItem":       item.NewStack(item.Stick{}, 5).WithItem(block.Air{}),
		"ReadNBT":        item.ReadNBT(map[string]any{"Name": "minecraft:air", "Count": uint8(5)}, nil),
	} {
		if !s.Empty() || s.Item() != nil {
			t.Errorf("%v: expected empty stack, got %v", name, s)
		}
	}
}

// TestStackEmptyAllocs checks that Empty does not encode the item, which allocates for blocks with composed names.
func TestStackEmptyAllocs(t *testing.T) {
	s := item.NewStack(block.Copper{Type: block.CutCopper(), Waxed: true}, 1)
	if n := testing.AllocsPerRun(100, func() { _ = s.Empty() }); n != 0 {
		t.Fatalf("expected no allocations, got %v", n)
	}
}
