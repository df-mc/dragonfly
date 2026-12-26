package chunk

import (
	"fmt"
	"hash/fnv"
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
		width        int
		fill, spread uint64 // Digests of the light levels after either stage.
	}{
		{r: cube.Range{-64, 319}, width: 3, fill: 0x43b1ae50089e8d6, spread: 0x4a630a47277f5de3},
		{r: cube.Range{0, 127}, width: 3, fill: 0x1b97c5bbd7b480b8, spread: 0xe131b2f51f0d545a},
		{r: cube.Range{-512, -385}, width: 5, fill: 0xec6ee921253af4e5, spread: 0x53e0869957510e9f},
	} {
		t.Run(fmt.Sprint(test.r, test.width), func(t *testing.T) {
			t.Parallel()
			const base = -2
			area := make([]*Chunk, test.width*test.width)
			for i := range area {
				x, z := base+i%test.width, base+i/test.width
				area[i] = lightTestChunk(x, z, test.r)
				LightArea(area[i:i+1], x, z).Fill()
			}
			if got := lightDigest(area); got != test.fill {
				t.Errorf("light after Fill has digest %#x, want %#x", got, test.fill)
			}
			LightArea(area, base, base).Spread()
			if got := lightDigest(area); got != test.spread {
				t.Errorf("light after Spread has digest %#x, want %#x", got, test.spread)
			}
		})
	}
}

// lightTestChunk creates a chunk with an uneven surface and caves, overhangs and light sources across its edges.
func lightTestChunk(chunkX, chunkZ int, r cube.Range) *Chunk {
	c := New(lightTestRegistry{}, r)
	for x := chunkX << 4; x < (chunkX+1)<<4; x++ {
		for z := chunkZ << 4; z < (chunkZ+1)<<4; z++ {
			surface := r.Max() - 16 - int(lightTestHash(x>>2, 0, z>>2)%24)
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
