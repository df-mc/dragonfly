package model

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
)

// Leaves is a model for leaves-like blocks. These blocks have a full collision box, but none of their faces
// are solid.
type Leaves struct{}

// BBox returns a physics.BBox that spans a full block. The slice returned must not be modified.
func (Leaves) BBox(cube.Pos, world.BlockSource) []cube.BBox {
	return fullBBoxes
}

// FaceSolid always returns false.
func (Leaves) FaceSolid(cube.Pos, cube.Face, world.BlockSource) bool {
	return false
}
