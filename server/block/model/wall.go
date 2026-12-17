package model

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
)

// Wall is a model used by all wall types.
type Wall struct {
	// NorthConnection is the height of the connection for the north direction.
	NorthConnection float64
	// EastConnection is the height of the connection for the east direction.
	EastConnection float64
	// SouthConnection is the height of the connection for the south direction.
	SouthConnection float64
	// WestConnection is the height of the connection for the west direction.
	WestConnection float64
	// Post is if the wall is the full height of a block or not.
	Post bool
}

// wallStraightInset is the distance that the collision of a straight wall without a post is narrower than its outline on
// either side.
const wallStraightInset = 0.0625

// BBox returns a single collision box around the post and connected arms. It is as high as that of a fence, regardless of
// the height of the outline.
func (w Wall) BBox(cube.Pos, world.BlockSource) []cube.BBox {
	north, east, south, west := w.NorthConnection > 0, w.EastConnection > 0, w.SouthConnection > 0, w.WestConnection > 0

	box := cube.Box(0.25, 0, 0.25, 0.75, fenceHeight, 0.75)
	if north {
		box = box.ExtendTowards(cube.FaceNorth, 0.25)
	}
	if east {
		box = box.ExtendTowards(cube.FaceEast, 0.25)
	}
	if south {
		box = box.ExtendTowards(cube.FaceSouth, 0.25)
	}
	if west {
		box = box.ExtendTowards(cube.FaceWest, 0.25)
	}
	if !w.Post && north == south && east == west && north != east {
		if north {
			box = box.Stretch(cube.X, -wallStraightInset)
		} else {
			box = box.Stretch(cube.Z, -wallStraightInset)
		}
	}
	return []cube.BBox{box}
}

// OutlineBoxes returns the boxes of a model that rays hit and previews show. These are the same as the collision boxes
// of the model, except for a Wall, which collides as a single box that is higher than it looks.
func OutlineBoxes(m world.BlockModel, pos cube.Pos, src world.BlockSource) []cube.BBox {
	if wall, ok := m.(Wall); ok {
		return wall.Outline()
	}
	return m.BBox(pos, src)
}

// Outline returns the visible boxes for the post and connected arms.
func (w Wall) Outline() []cube.BBox {
	postHeight := 0.8125
	if w.Post {
		postHeight = 1
	}
	boxes := []cube.BBox{cube.Box(0.25, 0, 0.25, 0.75, postHeight, 0.75)}
	if w.NorthConnection > 0 {
		boxes = append(boxes, cube.Box(0.25, 0, 0, 0.75, w.NorthConnection, 0.25))
	}
	if w.EastConnection > 0 {
		boxes = append(boxes, cube.Box(0.75, 0, 0.25, 1, w.EastConnection, 0.75))
	}
	if w.SouthConnection > 0 {
		boxes = append(boxes, cube.Box(0.25, 0, 0.75, 0.75, w.SouthConnection, 1))
	}
	if w.WestConnection > 0 {
		boxes = append(boxes, cube.Box(0, 0, 0.25, 0.25, w.WestConnection, 0.75))
	}
	return boxes
}

// FaceSolid returns true if the face is in the Y axis.
func (w Wall) FaceSolid(_ cube.Pos, face cube.Face, _ world.BlockSource) bool {
	return face.Axis() == cube.Y
}
