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
	fence, tall := block.WoodFence{Wood: block.OakWood()}, modelBlock{model: tallModel{}}
	tests := map[string]struct {
		pos              cube.Pos
		block            world.Block
		player, deltaPos mgl64.Vec3
		want             bool
	}{
		"solid":                     {block: block.Stone{}, player: mgl64.Vec3{0.5, 1, 0.5}, want: true},
		"above solid":               {block: block.Stone{}, player: mgl64.Vec3{0.5, 1.1, 0.5}},
		"edge of solid":             {block: block.Stone{}, player: mgl64.Vec3{-0.29, 1, 0.5}, want: true},
		"beside solid":              {block: block.Stone{}, player: mgl64.Vec3{-0.31, 1, 0.5}},
		"negative coordinates":      {pos: cube.Pos{-3, -5, -7}, block: block.Stone{}, player: mgl64.Vec3{-2.5, -4, -6.5}, want: true},
		"jumped off solid":          {block: block.Stone{}, player: mgl64.Vec3{0.5, 1.4, 0.5}, deltaPos: mgl64.Vec3{0, 0.4}, want: true},
		"walked off solid":          {block: block.Stone{}, player: mgl64.Vec3{1.4, 1, 0.5}, deltaPos: mgl64.Vec3{0.2}, want: true},
		"fence":                     {block: fence, player: mgl64.Vec3{0.5, 1.5, 0.5}, want: true},
		"above fence":               {block: fence, player: mgl64.Vec3{0.5, 1.6, 0.5}},
		"slab":                      {block: block.Slab{Block: block.Stone{}}, player: mgl64.Vec3{0.5, 0.5, 0.5}, want: true},
		"above slab":                {block: block.Slab{Block: block.Stone{}}, player: mgl64.Vec3{0.5, 1, 0.5}},
		"open shulker box":          {block: openShulkerBox(cube.FaceUp), player: mgl64.Vec3{0.5, 1.5, 0.5}, want: true},
		"open shulker box sideways": {block: openShulkerBox(cube.FaceWest), player: mgl64.Vec3{-0.5, 1, 0.5}, want: true},
		"open shulker box overhead": {pos: cube.Pos{0, 2, 0}, block: openShulkerBox(cube.FaceDown), player: mgl64.Vec3{0.5, 0, 0.5}},
		"tall custom model":         {block: tall, player: mgl64.Vec3{0.5, 1.75, 0.5}, want: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, test.player, func(tx *world.Tx, p *Player) {
				tx.SetBlock(test.pos, test.block, nil)
				if got := p.checkOnGround(test.deltaPos); got != test.want {
					t.Errorf("checkOnGround() = %v, want %v", got, test.want)
				}
			})
		})
	}
}

func TestCheckBlockCollisionsGliding(t *testing.T) {
	beside, fence := cube.Pos{1, 0, 0}, block.WoodFence{Wood: block.OakWood()}
	tests := map[string]struct {
		pos                  cube.Pos
		block                world.Block
		player, vel          mgl64.Vec3
		horizontal, vertical bool
	}{
		"solid below":          {block: block.Stone{}, player: mgl64.Vec3{0.5, 1.1, 0.5}, vel: mgl64.Vec3{0, -0.2}, vertical: true},
		"solid beside":         {pos: beside, block: block.Stone{}, player: mgl64.Vec3{0.5, 0, 0.5}, vel: mgl64.Vec3{0.3}, horizontal: true},
		"away from solid":      {pos: beside, block: block.Stone{}, player: mgl64.Vec3{0.5, 0, 0.5}, vel: mgl64.Vec3{-0.3}},
		"no velocity":          {pos: beside, block: block.Stone{}, player: mgl64.Vec3{0.7, 0, 0.5}},
		"negative coordinates": {pos: cube.Pos{-3, -5, -7}, block: block.Stone{}, player: mgl64.Vec3{-1.6, -5, -6.5}, vel: mgl64.Vec3{-0.2}, horizontal: true},
		"top of fence":         {pos: beside, block: fence, player: mgl64.Vec3{0.5, 1.4, 0.5}, vel: mgl64.Vec3{0.7}, horizontal: true},
		"over fence":           {pos: beside, block: fence, player: mgl64.Vec3{0.5, 1.5, 0.5}, vel: mgl64.Vec3{0.7}},
		"open shulker box":     {pos: cube.Pos{2, 0, 0}, block: openShulkerBox(cube.FaceWest), player: mgl64.Vec3{0.5, 0, 0.5}, vel: mgl64.Vec3{0.8}, horizontal: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, test.player, func(tx *world.Tx, p *Player) {
				tx.SetBlock(test.pos, test.block, nil)
				p.gliding, p.collidedHorizontally, p.collidedVertically = true, true, true
				p.checkBlockCollisions(test.vel)
				if p.collidedHorizontally != test.horizontal || p.collidedVertically != test.vertical {
					t.Errorf("collided horizontally, vertically = %v, %v, want %v, %v", p.collidedHorizontally, p.collidedVertically, test.horizontal, test.vertical)
				}
			})
		})
	}
}

// Blocks must keep affecting players inside them, even if those players do not glide or move.
func TestCheckBlockCollisionsNotGliding(t *testing.T) {
	withPlayer(t, mgl64.Vec3{0.5, 0, 0.5}, func(tx *world.Tx, p *Player) {
		tx.SetBlock(cube.Pos{}, block.Cobweb{}, nil)
		tx.SetBlock(cube.Pos{1, 0, 0}, block.Stone{}, nil)
		for _, vel := range []mgl64.Vec3{{}, {0.3}} {
			p.fallDistance, p.collidedHorizontally, p.collidedVertically = 5, true, true
			p.checkBlockCollisions(vel)
			if p.fallDistance != 0 {
				t.Errorf("velocity %v: cobweb did not reset fall distance", vel)
			}
			if p.collidedHorizontally || p.collidedVertically {
				t.Errorf("velocity %v: collided horizontally, vertically = %v, %v, want false, false", vel, p.collidedHorizontally, p.collidedVertically)
			}
		}
	})
}

// A move too fast to check collisions for may not deal damage for a collision of an earlier move.
func TestMoveFastWhileGliding(t *testing.T) {
	withPlayer(t, mgl64.Vec3{0.5, 0, 0.5}, func(tx *world.Tx, p *Player) {
		p.gliding, p.collidedHorizontally = true, true
		p.Move(mgl64.Vec3{4}, 0, 0)
		if p.Health() != p.MaxHealth() {
			t.Errorf("health = %v after gliding through air, want %v", p.Health(), p.MaxHealth())
		}
	})
}

// The slice returned by model.Solid is shared, so placing a block may not translate it in place.
func TestObstructedPosKeepsModel(t *testing.T) {
	withPlayer(t, mgl64.Vec3{5.5, 3, 5.5}, func(tx *world.Tx, p *Player) {
		if obstructed, selfOnly := p.obstructedPos(cube.Pos{5, 4, 5}, block.Stone{}); !obstructed || !selfOnly {
			t.Errorf("obstructedPos() = %v, %v inside player, want true, true", obstructed, selfOnly)
		}
	})
	if got, want := (model.Solid{}).BBox(cube.Pos{}, nil)[0], cube.Box(0, 0, 0, 1, 1, 1); got != want {
		t.Errorf("model.Solid BBox = %v after placement, want %v", got, want)
	}
}

func TestCollisionAllocations(t *testing.T) {
	for name, floor := range map[string]world.Block{"stone": block.Stone{}, "slab": block.Slab{Block: block.Stone{}, Top: true}} {
		t.Run(name, func(t *testing.T) {
			withPlayer(t, mgl64.Vec3{0.5, 1, 0.5}, func(tx *world.Tx, p *Player) {
				for pos := range cube.Range3D(cube.Pos{-2, 0, -2}, cube.Pos{2, 0, 2}) {
					tx.SetBlock(pos, floor, nil)
				}
				p.gliding = true
				vel := mgl64.Vec3{0.2, -0.1, 0.2}
				if n := testing.AllocsPerRun(100, func() {
					p.checkBlockCollisions(vel)
					p.checkOnGround(vel)
					p.mc.CheckCollision(tx, p, p.Position(), vel)
				}); n != 0 {
					t.Errorf("checking collisions allocated %v times, want 0", n)
				}
			})
		})
	}
}

// withPlayer runs f with a player at the position passed in a new, empty world.
func withPlayer(t *testing.T, pos mgl64.Vec3, f func(tx *world.Tx, p *Player)) {
	t.Helper()
	w := world.New()
	t.Cleanup(func() { _ = w.Close() })

	if err := w.Do(func(tx *world.Tx) {
		handle := world.EntitySpawnOpts{Position: pos}.New(Type, Config{Position: pos})
		f(tx, tx.AddEntity(handle).(*Player))
	}).Wait(context.Background()); err != nil {
		t.Fatalf("world task failed: %v", err)
	}
}

// modelBlock is a block with a custom model. It embeds a block with NBT, as the world only stores the Go value of those.
type modelBlock struct {
	block.ShulkerBox
	model world.BlockModel
}

// Model ...
func (b modelBlock) Model() world.BlockModel { return b.model }

// openShulkerBox returns a shulker box with a lid that is fully open in the direction passed.
func openShulkerBox(facing cube.Face) world.Block {
	return modelBlock{model: model.Shulker{Facing: facing, Progress: 10}}
}

// tallModel is a model that extends further out of its own block than that of any vanilla block.
type tallModel struct{ model.Solid }

// BBox ...
func (tallModel) BBox(cube.Pos, world.BlockSource) []cube.BBox {
	return []cube.BBox{cube.Box(0, 0, 0, 1, 1.75, 1)}
}
