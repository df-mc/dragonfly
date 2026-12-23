package player

import (
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/enchantment"
	"github.com/df-mc/dragonfly/server/item/potion"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

type legacyFreeArrows struct{ item.EnchantmentType }

func (legacyFreeArrows) ConsumesArrows() bool { return false }

func TestBowArrowConsumption(t *testing.T) {
	for _, tc := range []struct {
		name              string
		tip               potion.Potion
		enchant           item.EnchantmentType
		creative, consume bool
	}{
		{"plain", potion.Water(), nil, false, true},
		{"plain infinity", potion.Water(), enchantment.Infinity, false, false},
		{"tipped", potion.Slowness(), nil, false, true},
		{"tipped infinity", potion.Slowness(), enchantment.Infinity, false, true},
		{"creative tipped infinity", potion.Slowness(), enchantment.Infinity, true, false},
		{"custom free arrows", potion.Slowness(), legacyFreeArrows{enchantment.Infinity}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := world.Config{Entities: entity.DefaultRegistry, Synchronous: true}.New()
			defer w.Close()
			if err := w.Do(func(tx *world.Tx) {
				makePlayer := func(pos mgl64.Vec3) *Player {
					return tx.AddEntity((world.EntitySpawnOpts{}).New(Type, Config{Position: pos, GameMode: world.GameModeSurvival})).(*Player)
				}
				p := makePlayer(mgl64.Vec3{0.5, 65, 0.5})
				tx.SetBlock(cube.Pos{0, 66, 7}, block.Stone{}, nil)
				bow := item.NewStack(item.Bow{}, 1)
				if tc.enchant != nil {
					bow = bow.WithEnchantments(item.NewEnchantment(tc.enchant, 1))
				}
				if tc.creative {
					p.SetGameMode(world.GameModeCreative)
				}
				p.SetHeldItems(bow, item.Stack{})
				ammo := item.NewStack(item.Arrow{Tip: tc.tip}, 2)
				if err := p.Inventory().SetItem(9, ammo); err != nil {
					t.Fatal(err)
				}
				p.UseItem()
				p.usingSince = time.Now().Add(-time.Second)
				p.ReleaseItem()

				want, recovered := 2, 0
				if tc.consume {
					want, recovered = 1, 1
				}
				left, _ := p.Inventory().Item(9)
				if !left.Equal(ammo.Grow(want - 2)) {
					t.Errorf("arrows left: %d, want %d", left.Count(), want)
				}
				var shot *entity.Ent
				for e := range tx.Entities() {
					if e.H().Type() == entity.ArrowType {
						if shot != nil {
							t.Fatal("multiple arrows")
						}
						shot = e.(*entity.Ent)
					}
				}
				if shot == nil || shot.Behaviour().(*entity.ProjectileBehaviour).Potion() != tc.tip {
					t.Fatal("expected an arrow with the selected tip")
				}
				for tick := int64(0); tick < 5; tick++ {
					shot.Tick(tx, tick)
				}
				if shot.Position().Z() < 6.9 || shot.Position().Z() > 7.1 {
					t.Fatalf("arrow missed wall: %v", shot.Position())
				}
				collector := makePlayer(mgl64.Vec3{0.5, 65, 6.5})
				for tick := int64(5); tick < 20 && !shot.H().Closed(); tick++ {
					shot.Tick(tx, tick)
				}
				got, _ := collector.Inventory().Item(0)
				if got.Count() != recovered || (recovered != 0 && !got.Comparable(ammo)) {
					t.Errorf("recovered %v, want %d matching arrows", got, recovered)
				}
			}).Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
