package world

import (
	_ "embed"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var (
	//go:embed voxel_shapes.nbt
	voxelShapeData     []byte
	vanillaVoxelShapes protocol.VoxelShapes
)

func init() {
	var raw struct {
		Shapes []struct {
			Cells struct {
				XSize   uint8   `nbt:"x_size"`
				YSize   uint8   `nbt:"y_size"`
				ZSize   uint8   `nbt:"z_size"`
				Storage []uint8 `nbt:"storage"`
			} `nbt:"cells"`
			XCoordinates []float32 `nbt:"x_coordinates"`
			YCoordinates []float32 `nbt:"y_coordinates"`
			ZCoordinates []float32 `nbt:"z_coordinates"`
		} `nbt:"shapes"`
		NameMap []struct {
			Name string `nbt:"name"`
			ID   int16  `nbt:"id"`
		} `nbt:"name_map"`
		CustomShapeCount int16 `nbt:"custom_shape_count"`
	}
	if err := nbt.Unmarshal(voxelShapeData, &raw); err != nil {
		panic(err)
	}
	shapes := make([]protocol.VoxelShape, len(raw.Shapes))
	for i, s := range raw.Shapes {
		shapes[i] = protocol.VoxelShape{
			Cells: protocol.VoxelCells{
				XSize:   s.Cells.XSize,
				YSize:   s.Cells.YSize,
				ZSize:   s.Cells.ZSize,
				Storage: s.Cells.Storage,
			},
			XCoordinates: s.XCoordinates,
			YCoordinates: s.YCoordinates,
			ZCoordinates: s.ZCoordinates,
		}
	}
	names := make([]protocol.VoxelShapeNameEntry, len(raw.NameMap))
	for i, n := range raw.NameMap {
		names[i] = protocol.VoxelShapeNameEntry{
			Name: n.Name,
			ID:   uint16(n.ID),
		}
	}
	vanillaVoxelShapes = protocol.VoxelShapes{
		Shapes:           shapes,
		NameMap:          names,
		CustomShapeCount: uint16(raw.CustomShapeCount),
	}
}

// VoxelShapes returns the vanilla voxel shapes and name mappings sent before
// StartGame so the client can resolve block collision geometry.
func VoxelShapes() protocol.VoxelShapes {
	return vanillaVoxelShapes
}
