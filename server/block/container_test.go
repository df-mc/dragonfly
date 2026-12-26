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

// TestFurnaceSurvivesViewerPanic ensures a panicking viewer, which the World
// may recover from, neither leaves the furnace locked nor its items out of sync
// with its progress.
func TestFurnaceSurvivesViewerPanic(t *testing.T) {
	fail := func() { panic("viewer") }
	for name, v := range map[string]*containerViewer{
		"progress": {progress: fail},
		"slots":    {slots: fail},
	} {
		t.Run(name, func(t *testing.T) {
			// One tick away from finishing, with no burning fuel left.
			f := block.Furnace{}.DecodeNBT(map[string]any{"CookTime": int16(199)}).(block.Furnace)
			inv := f.Inventory(nil, cube.Pos{})
			_ = inv.SetItem(0, item.NewStack(block.Sand{}, 2))
			_ = inv.SetItem(1, item.NewStack(item.Coal{}, 2))
			f.AddViewer(v, nil, cube.Pos{})

			finishes(t, func() {
				defer func() {
					if r := recover(); r != "viewer" {
						t.Errorf("recovered %v, want the panic of the viewer", r)
					}
				}()
				f.Tick(0, cube.Pos{}, nil)
			})
			finishes(t, func() { f.Durations() })

			want := []item.Stack{item.NewStack(block.Sand{}, 1), item.NewStack(item.Coal{}, 1), item.NewStack(block.Glass{}, 1)}
			for slot, it := range inv.Slots() {
				if !it.Equal(want[slot]) {
					t.Errorf("slot %v = %v, want %v", slot, it, want[slot])
				}
			}
		})
	}
}

// TestFurnaceKeepsSlotsChangedByViewer ensures a viewer may take the product
// when shown that smelting finished.
func TestFurnaceKeepsSlotsChangedByViewer(t *testing.T) {
	f := block.Furnace{}.DecodeNBT(map[string]any{"CookTime": int16(199)}).(block.Furnace)
	inv := f.Inventory(nil, cube.Pos{})
	_ = inv.SetItem(0, item.NewStack(block.Sand{}, 1))
	_ = inv.SetItem(1, item.NewStack(item.Coal{}, 1))

	var taken item.Stack
	f.AddViewer(&containerViewer{progress: func() {
		taken, _ = inv.Item(2)
		_ = inv.SetItem(2, item.Stack{})
	}}, nil, cube.Pos{})
	w := world.Config{Synchronous: true}.New()
	finishes(t, func() {
		w.Do(func(tx *world.Tx) { f.Tick(0, cube.Pos{}, tx) })
	})
	_ = w.Close()

	if want := item.NewStack(block.Glass{}, 1); !taken.Equal(want) {
		t.Errorf("viewer took %v, want %v", taken, want)
	}
	if !inv.Empty() {
		t.Errorf("inventory = %v after taking the product, want it to be empty", inv)
	}
}

// TestViewersMayCallContainer ensures viewers may use a container that shows
// them its progress.
func TestViewersMayCallContainer(t *testing.T) {
	f, stand := block.NewFurnace(cube.North), block.NewBrewingStand()
	fv, sv := &containerViewer{}, &containerViewer{}
	fv.progress = func() {
		f.Durations()
		f.RemoveViewer(fv, nil, cube.Pos{})
	}
	sv.progress = func() {
		stand.Fuel()
		stand.RemoveViewer(sv, nil, cube.Pos{})
	}
	f.AddViewer(fv, nil, cube.Pos{})
	stand.AddViewer(sv, nil, cube.Pos{})

	finishes(t, func() { f.Tick(0, cube.Pos{}, nil) })
	finishes(t, func() { stand.Tick(0, cube.Pos{}, nil) })
}

// TestBrewingStandUsableInSoundHandler ensures the stand is unlocked and holds
// its new items by the time viewers and Handlers learn that brewing finished.
func TestBrewingStandUsableInSoundHandler(t *testing.T) {
	recipe.Register(recipe.NewPotion(
		item.NewStack(item.Potion{Type: potion.Water()}, 1), item.NewStack(block.NetherWart{}, 1),
		item.NewStack(item.Potion{Type: potion.Awkward()}, 1),
	))
	w := world.Config{Synchronous: true}.New()

	stand := block.BrewingStand{}.DecodeNBT(map[string]any{
		"CookTime": int16(1), "FuelAmount": int16(1), "FuelTotal": int16(20),
	}).(block.BrewingStand)
	inv := stand.Inventory(nil, cube.Pos{})
	_ = inv.SetItem(0, item.NewStack(block.NetherWart{}, 1))
	_ = inv.SetItem(1, item.NewStack(item.Potion{Type: potion.Water()}, 1))

	var viewed, brewed item.Stack
	stand.AddViewer(&containerViewer{progress: func() { viewed, _ = inv.Item(1) }}, nil, cube.Pos{})
	w.Handle(soundHandler{f: func(s world.Sound) {
		if _, ok := s.(sound.PotionBrewed); ok {
			stand.Duration()
			brewed, _ = inv.Item(1)
		}
	}})
	finishes(t, func() {
		w.Do(func(tx *world.Tx) { stand.Tick(0, cube.Pos{}, tx) })
	})
	// Not deferred: closing hangs as well if the stand is still locked.
	_ = w.Close()
	if want := (item.Potion{Type: potion.Awkward()}); viewed.Item() != want || brewed.Item() != want {
		t.Fatalf("potion shown to viewer = %v, in sound handler = %v, want awkward potions", viewed, brewed)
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

// containerViewer calls its functions, if set, when shown progress or slots.
type containerViewer struct {
	world.NopViewer
	progress, slots func()
}

func (v *containerViewer) ViewSlotChange(int, item.Stack) {
	if v.slots != nil {
		v.slots()
	}
}

func (v *containerViewer) ViewFurnaceUpdate(_, _, _, _, _, _ time.Duration) {
	if v.progress != nil {
		v.progress()
	}
}

func (v *containerViewer) ViewBrewingUpdate(_, _ time.Duration, _, _, _, _ int32) {
	if v.progress != nil {
		v.progress()
	}
}

type soundHandler struct {
	world.NopHandler
	f func(world.Sound)
}

func (h soundHandler) HandleSound(_ *world.Context, s world.Sound, _ mgl64.Vec3) { h.f(s) }
