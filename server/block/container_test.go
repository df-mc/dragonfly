package block_test

import (
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/potion"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/sound"
	"github.com/go-gl/mathgl/mgl64"
)

// TestFurnaceUnlockedAfterViewerPanic ensures a panic while ticking, which the
// World may recover from, does not leave the furnace locked.
func TestFurnaceUnlockedAfterViewerPanic(t *testing.T) {
	f := block.NewFurnace(cube.North)
	inv := f.Inventory(nil, cube.Pos{})
	_ = inv.SetItem(0, item.NewStack(block.Sand{}, 1))
	_ = inv.SetItem(1, item.NewStack(item.Coal{}, 1))
	f.AddViewer(panicViewer{}, nil, cube.Pos{})

	finishes(t, func() {
		defer func() {
			if recover() == nil {
				t.Error("expected the viewer to panic")
			}
		}()
		f.Tick(0, cube.Pos{}, nil)
	})
	finishes(t, func() { f.Durations() })
}

// TestBrewingStandUsableInSoundHandler ensures the stand is unlocked and holds
// its new items by the time a Handler learns that brewing finished.
func TestBrewingStandUsableInSoundHandler(t *testing.T) {
	recipe.Register(recipe.NewPotion(
		item.NewStack(item.Potion{Type: potion.Water()}, 1), item.NewStack(block.NetherWart{}, 1),
		item.NewStack(item.Potion{Type: potion.Awkward()}, 1),
	))
	w := world.Config{Synchronous: true}.New()
	defer w.Close()

	stand := block.BrewingStand{}.DecodeNBT(map[string]any{
		"CookTime": int16(1), "FuelAmount": int16(1), "FuelTotal": int16(20),
	}).(block.BrewingStand)
	inv := stand.Inventory(nil, cube.Pos{})
	_ = inv.SetItem(0, item.NewStack(block.NetherWart{}, 1))
	_ = inv.SetItem(1, item.NewStack(item.Potion{Type: potion.Water()}, 1))

	var brewed item.Stack
	w.Handle(soundHandler{f: func(s world.Sound) {
		if _, ok := s.(sound.PotionBrewed); ok {
			stand.Duration()
			brewed, _ = inv.Item(1)
		}
	}})
	finishes(t, func() {
		w.Do(func(tx *world.Tx) { stand.Tick(0, cube.Pos{}, tx) })
	})
	if brewed.Item() != (item.Potion{Type: potion.Awkward()}) {
		t.Fatalf("potion in sound handler = %v, want an awkward potion", brewed)
	}
}

// finishes fails the test if f does not return.
func finishes(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("container deadlocked")
	}
}

type panicViewer struct{ world.NopViewer }

func (panicViewer) ViewSlotChange(int, item.Stack) {}

func (panicViewer) ViewFurnaceUpdate(_, _, _, _, _, _ time.Duration) { panic("viewer") }

type soundHandler struct {
	world.NopHandler
	f func(world.Sound)
}

func (h soundHandler) HandleSound(_ *world.Context, s world.Sound, _ mgl64.Vec3) { h.f(s) }
