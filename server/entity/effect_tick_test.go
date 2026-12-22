package entity_test

import (
	"image/color"
	"testing"
	"testing/synctest"
	"time"

	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/entity/effect"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

func TestWitherStewAndTotem(t *testing.T) {
	for _, tc := range []struct {
		name   string
		health float64
		tick   bool
	}{
		{"lethal tick", 1, true},
		{"direct lethal damage", 1, false},
		{"nonlethal tick", 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := (world.Config{Synchronous: true, RandomTickSpeed: -1}).New()
				defer w.Close()
				h := (world.EntitySpawnOpts{}).New(player.Type, player.Config{
					Position: mgl64.Vec3{0.5, 65, 0.5}, Health: tc.health, MaxHealth: 20,
					GameMode: world.GameModeSurvival, Food: 6,
				})
				if err := w.Do(func(tx *world.Tx) {
					p := tx.AddEntity(h).(*player.Player)
					p.AddEffect(effect.New(effect.Weakness, 1, time.Minute))
					stew := item.SuspiciousStew{Type: item.WitherStew()}
					p.SetHeldItems(item.NewStack(stew, 1), item.NewStack(item.Totem{}, 1))
					p.UseItem()
					time.Sleep(stew.ConsumeDuration())
					p.UseItem()
					if _, ok := p.Effect(effect.Wither); !ok {
						t.Fatal("stew did not apply wither")
					}
					if tc.tick {
						p.Tick(tx, 1)
					} else {
						p.Hurt(1, effect.WitherDamageSource{})
					}
					_, off := p.HeldItems()
					wither, withered := p.Effect(effect.Wither)
					_, weak := p.Effect(effect.Weakness)
					if tc.health > 1 {
						if !withered || wither.Tick() != 1 || wither.Duration() != 7*time.Second-time.Second/20 || !weak || off.Count() != 1 || p.Health() != tc.health-1 {
							t.Errorf("nonlethal tick: wither=%v tick=%d duration=%s weakness=%v offhand=%d health=%v", withered, wither.Tick(), wither.Duration(), weak, off.Count(), p.Health())
						}
						return
					}
					if p.Dead() || !off.Empty() || weak || withered {
						t.Errorf("after totem: dead=%v offhand=%d weakness=%v wither=%v", p.Dead(), off.Count(), weak, withered)
					}
					for _, want := range []struct {
						typ   effect.Type
						level int
					}{{effect.Regeneration, 2}, {effect.Absorption, 2}, {effect.FireResistance, 1}} {
						if got, ok := p.Effect(want.typ); !ok || got.Level() != want.level {
							t.Errorf("after totem: %T level=%d present=%v", want.typ, got.Level(), ok)
						}
					}
				}).Wait(t.Context()); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

type tickCallback struct {
	start func()
	apply func(effect.Effect)
}

func (c tickCallback) RGBA() color.RGBA { return color.RGBA{} }
func (c tickCallback) Start(world.Entity, int) {
	if c.start != nil {
		c.start()
	}
}
func (c tickCallback) End(world.Entity, int)                 {}
func (c tickCallback) Apply(_ world.Entity, e effect.Effect) { c.apply(e) }

func TestEffectTickCallback(t *testing.T) {
	for _, tc := range []struct {
		action       string
		level, ticks int
		duration     time.Duration
	}{
		{"keep", 1, 1, time.Second - time.Second/20},
		{"reject shorter", 1, 1, time.Second - time.Second/20},
		{"remove", 0, 0, 0},
		{"replace", 2, 0, time.Minute},
		{"restart", 1, 0, time.Second},
		{"remove and restart", 1, 0, time.Second},
	} {
		t.Run(tc.action, func(t *testing.T) {
			m := entity.NewEffectManager()
			callback := tickCallback{apply: func(current effect.Effect) {
				seen, ok := m.Effect(current.Type())
				if !ok || seen.Tick() != current.Tick() || seen.Duration() != current.Duration() {
					t.Errorf("callback sees tick=%d duration=%v present=%v, argument tick=%d duration=%v", seen.Tick(), seen.Duration(), ok, current.Tick(), current.Duration())
				}
				switch tc.action {
				case "reject shorter":
					m.Add(effect.New(current.Type().(effect.LastingType), 1, time.Second/2), nil)
				case "remove":
					m.Remove(current.Type(), nil)
				case "replace":
					m.Add(effect.New(current.Type().(effect.LastingType), 2, time.Minute), nil)
				case "remove and restart":
					m.Remove(current.Type(), nil)
					m.Add(current, nil)
				case "restart":
					m.Add(current, nil)
				}
			}}
			m.Add(effect.New(callback, 1, time.Second), nil)
			m.Add(effect.New(effect.Weakness, 1, time.Minute), nil)
			m.Tick(nil, nil)
			if other, ok := m.Effect(effect.Weakness); !ok || other.Tick() != 1 || other.Duration() != time.Minute-time.Second/20 {
				t.Errorf("unrelated effect: tick=%d duration=%v present=%v", other.Tick(), other.Duration(), ok)
			}
			got, ok := m.Effect(callback)
			if ok != (tc.level != 0) || got.Level() != tc.level || got.Tick() != tc.ticks || got.Duration() != tc.duration {
				t.Errorf("after %s: present=%v level=%d tick=%d duration=%v", tc.action, ok, got.Level(), got.Tick(), got.Duration())
			}
		})
	}
}

func TestEffectStartKeepsAddResult(t *testing.T) {
	m := entity.NewEffectManager()
	callback := tickCallback{start: func() { m.Tick(nil, nil) }, apply: func(effect.Effect) {}}
	added := m.Add(effect.New(callback, 1, time.Second), nil)
	current, ok := m.Effect(callback)
	if added.Tick() != 0 || !ok || current.Tick() != 1 {
		t.Errorf("add result tick=%d, stored tick=%d present=%v", added.Tick(), current.Tick(), ok)
	}
}
