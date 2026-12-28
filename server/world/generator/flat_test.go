package generator_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/biome"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/df-mc/dragonfly/server/world/generator"
)

func TestFlatGenerateChunk(t *testing.T) {
	br := world.NewBlockRegistry()
	br.RegisterBlockState(world.BlockState{Name: "test:flat"})
	br.Finalize()
	custom, ok := br.BlockByName("test:flat", nil)
	if !ok {
		t.Fatal("missing custom block")
	}
	for _, tt := range []struct {
		name   string
		r      cube.Range
		biome  world.Biome
		layers []world.Block
	}{
		{"Overworld", world.Overworld.Range(), biome.Plains{}, []world.Block{block.Grass{}, block.Dirt{}, block.Dirt{}, block.Bedrock{}}},
		{"Nether", world.Nether.Range(), biome.NetherWastes{}, []world.Block{block.Netherrack{}, block.Bedrock{}}},
		{"End", world.End.Range(), biome.End{}, nil},
		{"Partial", cube.Range{-16, 18}, biome.Plains{}, slices.Repeat([]world.Block{custom, block.Air{}, block.Dirt{}}, 7)},
		{"Short", cube.Range{-16, 2}, biome.Ocean{}, nil},
		{"Negative", cube.Range{-32, -1}, biome.Plains{}, []world.Block{custom}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := chunk.New(br, tt.r)
			for y := tt.r.Min(); y <= tt.r.Max(); y++ {
				c.SetBiome(7, int16(y), 5, 42)
				c.SetBlock(7, int16(y), 5, 0, br.BlockRuntimeID(block.Glowstone{}))
				c.SetBlock(7, int16(y), 5, 1, br.BlockRuntimeID(custom))
			}
			// Reference the original column-by-column writes, including the maximum Y offset.
			want := c.Clone()
			for x := range uint8(16) {
				for z := range uint8(16) {
					for dy := 0; dy <= tt.r.Max(); dy++ {
						y := int16(tt.r.Min() + dy)
						if dy < len(tt.layers) {
							want.SetBlock(x, y, z, 0, br.BlockRuntimeID(tt.layers[len(tt.layers)-1-dy]))
						}
						want.SetBiome(x, y, z, uint32(tt.biome.EncodeBiome()))
					}
				}
			}
			generator.NewFlatWithRegistry(tt.biome, tt.layers, br).GenerateChunk(world.ChunkPos{}, c)
			checkFlat(t, c, want)

			data := chunk.Encode(c, chunk.NetworkEncoding)
			wire := bytes.Join(append(data.SubChunks, data.Biomes), nil)
			decoded, err := chunk.NetworkDecode(br, wire, len(data.SubChunks), tt.r)
			if err != nil {
				t.Fatal(err)
			}
			checkFlat(t, decoded, want)
			decoded, err = chunk.DiskDecode(br, chunk.Encode(c, chunk.DiskEncoding), tt.r)
			if err != nil {
				t.Fatal(err)
			}
			checkFlat(t, decoded, want)
		})
	}
}

func checkFlat(t *testing.T, got, want *chunk.Chunk) {
	t.Helper()
	for x := range uint8(16) {
		for z := range uint8(16) {
			for y := int16(want.Range().Min()); y <= int16(want.Range().Max()); y++ {
				if a, b := got.Biome(x, y, z), want.Biome(x, y, z); a != b {
					t.Fatalf("biome at (%d, %d, %d) = %d, want %d", x, y, z, a, b)
				}
				for layer := range uint8(2) {
					if a, b := got.Block(x, y, z, layer), want.Block(x, y, z, layer); a != b {
						t.Fatalf("block at (%d, %d, %d) layer %d = %d, want %d", x, y, z, layer, a, b)
					}
				}
			}
		}
	}
}

func TestFlatUniformBiomes(t *testing.T) {
	br := world.DefaultBlockRegistry
	br.Finalize()
	f := generator.NewFlat(biome.Plains{}, nil)
	a, b := chunk.New(br, world.Overworld.Range()), chunk.New(br, world.Overworld.Range())
	f.GenerateChunk(world.ChunkPos{}, a)
	f.GenerateChunk(world.ChunkPos{1, 0}, b)
	// Each uniform section needs at most a header and a one-byte biome ID.
	if size := len(chunk.EncodeBiomes(a, chunk.NetworkEncoding)); size > 2*len(a.Sub()) {
		t.Errorf("expected compact uniform biomes, got %d network bytes", size)
	}
	a.SetBiome(0, 0, 0, 42)
	plains := uint32(biome.Plains{}.EncodeBiome())
	if a.Biome(0, 16, 0) != plains || b.Biome(0, 0, 0) != plains {
		t.Fatal("mutating a biome affected another section or chunk")
	}
}

func BenchmarkFlat(b *testing.B) {
	br := world.DefaultBlockRegistry
	br.Finalize()
	f := generator.NewFlat(biome.Plains{}, []world.Block{block.Grass{}, block.Dirt{}, block.Dirt{}, block.Bedrock{}})
	fresh := func() *chunk.Chunk {
		c := chunk.New(br, world.Overworld.Range())
		f.GenerateChunk(world.ChunkPos{}, c)
		return c
	}
	b.Run("Fresh", func(b *testing.B) {
		for b.Loop() {
			fresh()
		}
	})
	b.Run("FreshLightNetworkBiomes", func(b *testing.B) {
		var payload []byte
		for b.Loop() {
			c := fresh()
			chunk.LightArea([]*chunk.Chunk{c}, 0, 0).Fill()
			payload = chunk.EncodeBiomes(c, chunk.NetworkEncoding)
		}
		b.ReportMetric(float64(len(payload)), "biome-B/chunk")
	})
}
