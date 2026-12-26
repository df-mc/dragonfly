package model

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
)

// Carpet is a model for carpet-like extremely thin blocks.
type Carpet struct{}

// carpetBBoxes is the slice shared by all carpets.
var carpetBBoxes = []cube.BBox{cube.Box(0, 0, 0, 1, 0.0625, 1)}

// BBox returns a flat BBox with a width of 0.0625. The slice returned must not be modified.
func (Carpet) BBox(cube.Pos, world.BlockSource) []cube.BBox {
	return carpetBBoxes
}

// FaceSolid always returns false.
func (Carpet) FaceSolid(cube.Pos, cube.Face, world.BlockSource) bool {
	return false
}
