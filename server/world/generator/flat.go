package generator

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
)

// Flat is the flat generator of World. It generates flat worlds (like those in vanilla) with no other
// decoration. It may be constructed by calling NewFlat.
type Flat struct {
	// biome is the encoded biome that the generator should use.
	biome uint32
	// layers is a list of block runtime ID layers placed by the Flat generator. The layers are ordered in a way where
	// the last element in the slice is placed as the bottom-most block of the chunk.
	layers []uint32
}

// NewFlat creates a new Flat generator. Chunks generated are completely filled with the world.Biome passed. layers is a
// list of block layers placed by the Flat generator. The layers are ordered in a way where the last element in the
// slice is placed as the bottom-most block of the chunk.
func NewFlat(biome world.Biome, layers []world.Block) Flat {
	return NewFlatWithRegistry(biome, layers, world.DefaultBlockRegistry)
}

// NewFlatWithRegistry creates a new Flat generator using the block registry passed to resolve layers to runtime IDs.
// Use this constructor when the generator is used in a World with a non-default block registry.
func NewFlatWithRegistry(biome world.Biome, layers []world.Block, br world.BlockRegistry) Flat {
	f := Flat{
		biome:  uint32(biome.EncodeBiome()),
		layers: make([]uint32, len(layers)),
	}
	for i, b := range layers {
		f.layers[i] = br.BlockRuntimeID(b)
	}
	return f
}

// GenerateChunk ...
func (f Flat) GenerateChunk(pos world.ChunkPos, chunk *chunk.Chunk) {
	// Flat historically uses the maximum Y as an offset from the bottom.
	// This leaves the top four sections of the Overworld untouched.
	bottom, height := chunk.Range().Min(), chunk.Range().Max()+1
	var biomes [4][4][4]uint32
	for x := range biomes {
		for y := range biomes[x] {
			for z := range biomes[x][y] {
				biomes[x][y][z] = f.biome
			}
		}
	}
	sections := height / 16
	for i := range sections {
		chunk.SetBiomeSection(chunk.SubY(int16(i)), biomes)
	}

	n := int16(len(f.layers))
	for x := range uint8(16) {
		for z := range uint8(16) {
			for y := int16(0); y < n && int(y) < height; y++ {
				chunk.SetBlock(x, int16(bottom)+y, z, 0, f.layers[n-y-1])
			}
			// Preserve existing biomes beyond the end of a partial section.
			for y := sections * 16; y < height; y++ {
				chunk.SetBiome(x, int16(bottom+y), z, f.biome)
			}
		}
	}
}

// DefaultSpawn ...
func (f Flat) DefaultSpawn(dim world.Dimension) cube.Pos {
	return cube.Pos{0, dim.Range().Min() + len(f.layers) + 1, 0}
}
