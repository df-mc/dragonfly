package model

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
)

// TilledGrass is a model used for grass that has been tilled in some way, such as dirt paths and farmland.
type TilledGrass struct{}

// tilledGrassBBoxes is the slice shared by all tilled grass.
var tilledGrassBBoxes = []cube.BBox{full.ExtendTowards(cube.FaceUp, -0.0625)}

// BBox returns a physics.BBox that spans an entire block. The slice returned must not be modified.
func (TilledGrass) BBox(cube.Pos, world.BlockSource) []cube.BBox {
	return tilledGrassBBoxes
}

// FaceSolid always returns true.
func (TilledGrass) FaceSolid(cube.Pos, cube.Face, world.BlockSource) bool {
	return true
}
