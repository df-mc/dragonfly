package player

import (
	"context"
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/block/model"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

func TestCheckOnGround(t *testing.T) {
	origin, fence := cube.Pos{}, block.WoodFence{Wood: block.OakWood()}
	tests := map[string]struct {
		pos    cube.Pos
		block  world.Block
		player mgl64.Vec3
		want   bool
	}{
		"solid":                     {origin, block.Stone{}, mgl64.Vec3{0.5, 1, 0.5}, true},
		"above solid":               {origin, block.Stone{}, mgl64.Vec3{0.5, 1.1, 0.5}, false},
		"edge of solid":             {origin, block.Stone{}, mgl64.Vec3{-0.29, 1, 0.5}, true},
		"beside solid":              {origin, block.Stone{}, mgl64.Vec3{-0.31, 1, 0.5}, false},
		"negative coordinates":      {cube.Pos{-3, -5, -7}, block.Stone{}, mgl64.Vec3{-2.5, -4, -6.5}, true},
		"fence":                     {origin, fence, mgl64.Vec3{0.5, 1.5, 0.5}, true},
		"above fence":               {origin, fence, mgl64.Vec3{0.5, 1.6, 0.5}, false},
		"fence gate":                {origin, block.WoodFenceGate{Wood: block.OakWood()}, mgl64.Vec3{0.5, 1.5, 0.5}, true},
		"wall":                      {origin, block.Wall{Block: block.Cobblestone{}, Post: true}, mgl64.Vec3{0.5, 1, 0.5}, true},
		"bottom slab":               {origin, block.Slab{Block: block.Stone{}}, mgl64.Vec3{0.5, 0.5, 0.5}, true},
		"above bottom slab":         {origin, block.Slab{Block: block.Stone{}}, mgl64.Vec3{0.5, 1, 0.5}, false},
		"top slab":                  {origin, block.Slab{Block: block.Stone{}, Top: true}, mgl64.Vec3{0.5, 1, 0.5}, true},
		"stairs":                    {origin, block.Stairs{Block: block.Planks{}, Facing: cube.East}, mgl64.Vec3{0.75, 1, 0.5}, true},
		"beside stairs step":        {origin, block.Stairs{Block: block.Planks{}, Facing: cube.East}, mgl64.Vec3{0.1, 1, 0.5}, false},
		"closed shulker box":        {origin, shulkerBox(cube.FaceUp, false), mgl64.Vec3{0.5, 1.5, 0.5}, false},
		"open shulker box":          {origin, shulkerBox(cube.FaceUp, true), mgl64.Vec3{0.5, 1.5, 0.5}, true},
		"open shulker box sideways": {origin, shulkerBox(cube.FaceWest, true), mgl64.Vec3{-0.5, 1, 0.5}, true},
		"open shulker box overhead": {cube.Pos{0, 2, 0}, shulkerBox(cube.FaceDown, true), mgl64.Vec3{0.5, 0, 0.5}, false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, world.Config{}, test.player, func(tx *world.Tx, p *Player) {
				tx.SetBlock(test.pos, test.block, nil)
				if got := p.checkOnGround(mgl64.Vec3{}); got != test.want {
					t.Errorf("checkOnGround() = %v, want %v", got, test.want)
				}
			})
		})
	}
}

func TestCheckBlockCollisions(t *testing.T) {
	beside, fence := cube.Pos{1, 0, 0}, block.WoodFence{Wood: block.OakWood()}
	tests := map[string]struct {
		pos                  cube.Pos
		block                world.Block
		player, vel          mgl64.Vec3
		horizontal, vertical bool
	}{
		"solid below":               {cube.Pos{}, block.Stone{}, mgl64.Vec3{0.5, 1.1, 0.5}, mgl64.Vec3{0, -0.2}, false, true},
		"solid beside":              {beside, block.Stone{}, mgl64.Vec3{0.5, 0, 0.5}, mgl64.Vec3{0.3}, true, false},
		"away from solid":           {beside, block.Stone{}, mgl64.Vec3{0.5, 0, 0.5}, mgl64.Vec3{-0.3}, false, false},
		"no velocity":               {beside, block.Stone{}, mgl64.Vec3{0.7, 0, 0.5}, mgl64.Vec3{}, false, false},
		"negative coordinates":      {cube.Pos{-3, -5, -7}, block.Stone{}, mgl64.Vec3{-1.6, -5, -6.5}, mgl64.Vec3{-0.2}, true, false},
		"over slab":                 {beside, block.Slab{Block: block.Stone{}}, mgl64.Vec3{0.5, 0.5, 0.5}, mgl64.Vec3{0.3}, false, false},
		"slab beside":               {beside, block.Slab{Block: block.Stone{}}, mgl64.Vec3{0.5, 0.4, 0.5}, mgl64.Vec3{0.3}, true, false},
		"top of fence beside":       {beside, fence, mgl64.Vec3{0.5, 1.4, 0.5}, mgl64.Vec3{0.7}, true, false},
		"over fence":                {beside, fence, mgl64.Vec3{0.5, 1.5, 0.5}, mgl64.Vec3{0.7}, false, false},
		"closed shulker box beside": {cube.Pos{2, 0, 0}, shulkerBox(cube.FaceWest, false), mgl64.Vec3{0.5, 0, 0.5}, mgl64.Vec3{0.8}, false, false},
		"open shulker box beside":   {cube.Pos{2, 0, 0}, shulkerBox(cube.FaceWest, true), mgl64.Vec3{0.5, 0, 0.5}, mgl64.Vec3{0.8}, true, false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, world.Config{}, test.player, func(tx *world.Tx, p *Player) {
				tx.SetBlock(test.pos, test.block, nil)
				// Collisions of a previous tick must never carry over.
				p.collidedHorizontally, p.collidedVertically = true, true
				p.checkBlockCollisions(test.vel)
				if p.collidedHorizontally != test.horizontal || p.collidedVertically != test.vertical {
					t.Errorf("collided horizontally, vertically = %v, %v, want %v, %v", p.collidedHorizontally, p.collidedVertically, test.horizontal, test.vertical)
				}
			})
		})
	}
}

// Blocks must keep affecting players inside them that do not move.
func TestEntityInsideWithoutVelocity(t *testing.T) {
	var touchedPortal bool
	conf := world.Config{PortalDestination: func(world.Dimension) *world.World {
		touchedPortal = true
		return nil
	}}
	fallReset := func(p *Player) bool { return p.fallDistance == 0 }
	tests := map[string]struct {
		block    world.Block
		affected func(p *Player) bool
	}{
		"cobweb": {block.Cobweb{}, fallReset},
		"ladder": {block.Ladder{}, fallReset},
		"fire":   {block.Fire{}, func(p *Player) bool { return p.OnFireDuration() > 0 }},
		"portal": {block.Portal{Axis: cube.X}, func(*Player) bool { return touchedPortal }},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, conf, mgl64.Vec3{0.5, 0, 0.5}, func(tx *world.Tx, p *Player) {
				tx.SetBlock(cube.Pos{}, test.block, &world.SetOpts{DisableBlockUpdates: true})
				p.fallDistance = 5
				p.checkBlockCollisions(mgl64.Vec3{})
				if !test.affected(p) {
					t.Errorf("%T did not affect a player standing still inside it", test.block)
				}
			})
		})
	}
}

// The slice returned by model.Solid is shared, so placing a block may not translate it in place.
func TestObstructedPosKeepsModel(t *testing.T) {
	withPlayer(t, world.Config{}, mgl64.Vec3{5.5, 3, 5.5}, func(tx *world.Tx, p *Player) {
		if obstructed, selfOnly := p.obstructedPos(cube.Pos{5, 4, 5}, block.Stone{}); !obstructed || !selfOnly {
			t.Errorf("obstructedPos() = %v, %v inside player, want true, true", obstructed, selfOnly)
		}
		if obstructed, _ := p.obstructedPos(cube.Pos{5, 2, 5}, block.Stone{}); obstructed {
			t.Error("obstructedPos() = true below player, want false")
		}
	})
	if got, want := (model.Solid{}).BBox(cube.Pos{}, nil)[0], cube.Box(0, 0, 0, 1, 1, 1); got != want {
		t.Errorf("model.Solid BBox = %v after placement, want %v", got, want)
	}
}

// withPlayer runs f with a player at the position passed in a new, empty world.
func withPlayer(t *testing.T, conf world.Config, pos mgl64.Vec3, f func(tx *world.Tx, p *Player)) {
	t.Helper()
	w := conf.New()
	t.Cleanup(func() { _ = w.Close() })

	if err := w.Do(func(tx *world.Tx) {
		handle := world.EntitySpawnOpts{Position: pos}.New(Type, Config{Position: pos})
		f(tx, tx.AddEntity(handle).(*Player))
	}).Wait(context.Background()); err != nil {
		t.Fatalf("world task failed: %v", err)
	}
}

// openableShulkerBox is a shulker box with a lid that is either fully closed or fully open.
type openableShulkerBox struct {
	block.ShulkerBox
	open bool
}

// Model ...
func (s openableShulkerBox) Model() world.BlockModel {
	m := model.Shulker{Facing: s.Facing}
	if s.open {
		m.Progress = 10
	}
	return m
}

// shulkerBox returns a shulker box facing the direction passed.
func shulkerBox(facing cube.Face, open bool) world.Block {
	s := block.NewShulkerBox()
	s.Facing = facing
	return openableShulkerBox{ShulkerBox: s, open: open}
}
