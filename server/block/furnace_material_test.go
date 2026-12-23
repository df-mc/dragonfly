package block_test

import (
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/world"
	"testing"
)

func TestFurnaceMaterialRecipes(t *testing.T) {
	type oven interface {
		world.Block
		Tick(int64, cube.Pos, *world.Tx)
		Inventory(*world.Tx, cube.Pos) *inventory.Inventory
	}
	for _, tc := range []struct {
		name          string
		input, output world.Item
		xp            float64
	}{
		{"cactus", block.Cactus{}, item.Dye{Colour: item.ColourGreen()}, 0.2},
		{"basalt", block.Basalt{}, block.SmoothBasalt{}, 0.1},
		{"polished", block.Basalt{Polished: true}, nil, 0},
		{"sea pickle", block.SeaPickle{}, item.Dye{Colour: item.ColourLime()}, 0.1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ok := tc.input.(item.Smeltable)
			if ok {
				info := s.SmeltInfo()
				if info.Experience != tc.xp || info.Food || info.Ores {
					t.Errorf("smelting info: %+v", info)
				}
			} else if tc.output != nil {
				t.Errorf("%T is not smeltable", tc.input)
			}
			for _, o := range []struct {
				name           string
				b              oven
				ticks          int
				correctStation bool
			}{
				{"furnace", block.NewFurnace(cube.North), 200, true},
				{"smoker", block.NewSmoker(cube.North), 100, false},
				{"blast", block.NewBlastFurnace(cube.North), 100, false},
			} {
				t.Run(o.name, func(t *testing.T) {
					w := (world.Config{Synchronous: true, RandomTickSpeed: -1}).New()
					defer w.Close()
					if err := w.Do(func(tx *world.Tx) {
						pos := cube.Pos{8, 65, 8}
						tx.SetBlock(pos, o.b, nil)
						inv := o.b.Inventory(tx, pos)
						input, fuel := item.NewStack(tc.input, 1), item.NewStack(item.Coal{}, 1)
						_ = inv.SetItem(0, input)
						_ = inv.SetItem(1, fuel)
						for tick := 1; tick <= o.ticks; tick++ {
							tx.Block(pos).(oven).Tick(int64(tick), pos, tx)
						}
						left, _ := inv.Item(0)
						coal, _ := inv.Item(1)
						out, _ := inv.Item(2)
						if o.correctStation && tc.output != nil {
							if !left.Empty() || !coal.Empty() || !out.Equal(item.NewStack(tc.output, 1)) {
								t.Errorf("input %v, fuel %v, output %v", left, coal, out)
							}
						} else if !left.Equal(input) || !coal.Equal(fuel) || !out.Empty() {
							t.Errorf("unexpected smelt: input %v, fuel %v, output %v", left, coal, out)
						}
					}).Err(); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}
