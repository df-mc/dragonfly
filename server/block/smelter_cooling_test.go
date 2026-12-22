package block_test

import (
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/world"
)

func TestSmelterColdStartAfterLastFuelTick(t *testing.T) {
	type cooker interface {
		world.Block
		Inventory(*world.Tx, cube.Pos) *inventory.Inventory
		Durations() (time.Duration, time.Duration, time.Duration)
		EncodeNBT() map[string]any
	}
	for _, c := range []struct {
		name  string
		block cooker
		ticks int
	}{
		{"furnace", block.NewFurnace(cube.North), 200},
		{"smoker", block.NewSmoker(cube.North), 100},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := (world.Config{Synchronous: true, RandomTickSpeed: -1}).New()
			defer w.Close()
			pos := cube.Pos{8, 65, 8}
			raw := item.NewStack(item.Beef{}, 1)
			var inv *inventory.Inventory
			if err := w.Do(func(tx *world.Tx) {
				tx.SetBlock(pos, c.block, nil)
				inv = c.block.Inventory(tx, pos)
				_ = inv.SetItem(0, raw)
				_ = inv.SetItem(1, item.NewStack(item.Stick{}, 1))
			}).Err(); err != nil {
				t.Fatal(err)
			}
			w.AdvanceTick()
			_ = inv.SetItem(0, item.Stack{})
			for range 98 {
				w.AdvanceTick()
			}
			_ = inv.SetItem(0, raw)
			w.AdvanceTick()
			if fuel, _, cook := c.block.Durations(); fuel != 0 || cook != 50*time.Millisecond {
				t.Fatalf("last fuel tick: fuel %v, progress %v", fuel, cook)
			}
			w.AdvanceTick()
			if _, _, cook := c.block.Durations(); cook != 0 {
				t.Errorf("cooled progress: got %v, want zero", cook)
			}
			if n := c.block.EncodeNBT()["CookTime"]; n != int16(0) {
				t.Errorf("saved CookTime: got %v, want zero", n)
			}
			_ = inv.SetItem(1, item.NewStack(item.Coal{}, 1))
			for range c.ticks - 1 {
				w.AdvanceTick()
			}
			if s, _ := inv.Item(2); !s.Empty() {
				t.Fatal("finished too early")
			}
			w.AdvanceTick()
			in, _ := inv.Item(0)
			out, _ := inv.Item(2)
			if !in.Empty() || !out.Equal(item.NewStack(item.Beef{Cooked: true}, 1)) {
				t.Errorf("after %d ticks: input %v, output %v", c.ticks, in, out)
			}
		})
	}
}

func TestFurnaceStartsWithNegativeSavedProgress(t *testing.T) {
	for _, tc := range []struct {
		name string
		fuel item.Stack
		want time.Duration
	}{
		{"idle", item.Stack{}, 0},
		{"refueled", item.NewStack(item.Coal{}, 1), 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := (world.Config{Synchronous: true, RandomTickSpeed: -1}).New()
			defer w.Close()
			furnace := block.NewFurnace(cube.North)
			saved := furnace.EncodeNBT()
			saved["CookTime"] = int16(-1)
			furnace = furnace.DecodeNBT(saved).(block.Furnace)
			if err := w.Do(func(tx *world.Tx) {
				p := cube.Pos{8, 65, 8}
				tx.SetBlock(p, furnace, nil)
				inv := furnace.Inventory(tx, p)
				_ = inv.SetItem(0, item.NewStack(item.Beef{}, 1))
				_ = inv.SetItem(1, tc.fuel)
			}).Err(); err != nil {
				t.Fatal(err)
			}
			w.AdvanceTick()
			if _, _, got := furnace.Durations(); got != tc.want {
				t.Errorf("progress on first tick: got %v, want %v", got, tc.want)
			}
		})
	}
}
