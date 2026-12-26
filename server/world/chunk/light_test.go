package chunk

import (
	"fmt"
	"hash/fnv"
	"slices"
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
)

// lightTestRegistry holds blocks indexed by runtime ID: air, stone, water, leaves and three light sources, the last of
// which is opaque.
type lightTestRegistry struct{ BlockRegistry }

func (lightTestRegistry) AirRuntimeID() uint32 { return 0 }
func (lightTestRegistry) FilteringBlock(rid uint32) uint8 {
	return [...]uint8{0, 15, 2, 1, 0, 0, 15}[rid]
}
func (lightTestRegistry) LightBlock(rid uint32) uint8 {
	return [...]uint8{0, 0, 0, 0, 7, 14, 15}[rid]
}

// TestLightLevels verifies that every sky and block light level after both light stages is exactly as expected.
func TestLightLevels(t *testing.T) {
	for _, test := range []struct {
		r            cube.Range
		fill, spread uint64 // Digests of the light levels after either stage.
	}{
		{r: cube.Range{-64, 319}, fill: 0x401c99d277f05f43, spread: 0x8fc2329c65caeb93},
		{r: cube.Range{0, 127}, fill: 0x55caf3f27a4a126e, spread: 0x2c7cfeb8e0ad1ae4},
		{r: cube.Range{-512, -385}, fill: 0x60acec469962e48b, spread: 0xdaee0de8c949d5d0},
	} {
		t.Run(fmt.Sprint(test.r), func(t *testing.T) {
			t.Parallel()
			const base, width = -2, 4
			chunks := make([]*Chunk, width*width)
			for i := range chunks {
				x, z := base+i%width, base+i/width
				chunks[i] = lightTestChunk(x, z, test.r)
				LightArea(chunks[i:i+1], x, z).Fill()
			}
			if got := lightDigest(chunks); got != test.fill {
				t.Errorf("light after Fill has digest %#x, want %#x", got, test.fill)
			}
			// Spread the light of overlapping areas, like a World does when chunks are loaded one by one.
			for z := range width - 2 {
				for x := range width - 2 {
					i := z*width + x
					area := slices.Concat(chunks[i:i+3], chunks[i+width:i+width+3], chunks[i+2*width:i+2*width+3])
					LightArea(area, base+x, base+z).Spread()
					want := lightDigest(area)
					LightArea(area, base+x, base+z).Spread()
					if lightDigest(area) != want {
						t.Errorf("light changed after repeating Spread at %v, %v", x, z)
					}
				}
			}
			if got := lightDigest(chunks); got != test.spread {
				t.Errorf("light after Spread has digest %#x, want %#x", got, test.spread)
			}
		})
	}
}

// TestLightAreaWide verifies that light spreads between chunks at the far end of a very wide area.
func TestLightAreaWide(t *testing.T) {
	const width = 33
	var (
		r                = cube.Range{-64, 319}
		empty, dark, lit = New(lightTestRegistry{}, r), New(lightTestRegistry{}, r), New(lightTestRegistry{}, r)
	)
	lit.SetBlock(0, 300, 8, 0, 4)
	for _, c := range []*Chunk{empty, dark, lit} {
		LightArea([]*Chunk{c}, 0, 0).Fill()
	}
	area := slices.Repeat([]*Chunk{empty}, width*width)
	area[len(area)-2], area[len(area)-1] = dark, lit
	LightArea(area, 0, 0).Spread()
	if got := dark.BlockLight(11, 300, 8); got != 2 {
		t.Errorf("block light 5 blocks away from a source of level 7 is %v, want 2", got)
	}
}

// lightTestChunk creates a chunk with an uneven surface and caves, overhangs and light sources across its edges.
func lightTestChunk(chunkX, chunkZ int, r cube.Range) *Chunk {
	c := New(lightTestRegistry{}, r)
	for x := chunkX << 4; x < (chunkX+1)<<4; x++ {
		for z := chunkZ << 4; z < (chunkZ+1)<<4; z++ {
			surface := r.Max() - int(lightTestHash(x>>2, 0, z>>2)%24)
			for y := r.Min(); y <= surface; y++ {
				block := uint32(1)
				if lightTestHash((x+1)>>2, y>>2, (z+1)>>2)%5 < 2 {
					// Caves are mostly filled with air.
					block = max(lightTestHash(x, y, z)%128, 121) - 121
				}
				c.SetBlock(uint8(x&0xf), int16(y), uint8(z&0xf), 0, block)
				if block > 3 {
					// Submerge light sources using the second layer.
					c.SetBlock(uint8(x&0xf), int16(y), uint8(z&0xf), 1, 2)
				}
			}
		}
	}
	return c
}

func lightTestHash(x, y, z int) uint32 {
	h := uint32(x)*0x9e3779b1 ^ uint32(y)*0x85ebca77 ^ uint32(z)*0xc2b2ae3d
	h = (h ^ h>>15) * 0x2c1b3c6d
	return h ^ h>>13
}

// lightDigest returns a hash of all sky and block light levels in the chunks passed.
func lightDigest(chunks []*Chunk) uint64 {
	h := fnv.New64a()
	for _, c := range chunks {
		for _, sub := range c.sub {
			_, _ = h.Write(sub.skyLight)
			_, _ = h.Write(sub.blockLight)
		}
	}
	return h.Sum64()
}
