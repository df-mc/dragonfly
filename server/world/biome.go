package world

import (
	"image/color"
	"sync"
)

// Biome is a region in a world with distinct geographical features, flora, temperatures, humidity ratings,
// and sky, water, grass and foliage colours.
type Biome interface {
	// Temperature returns the temperature of the biome.
	Temperature() float64
	// Rainfall returns the rainfall of the biome.
	Rainfall() float64
	// Depth returns the depth of the biome.
	Depth() float64
	// Scale returns the scale of the biome.
	Scale() float64
	// WaterColour returns the water colour of the biome.
	WaterColour() color.RGBA
	// Tags returns the tags for the biome.
	Tags() []string
	// String returns the biome name as a string.
	String() string
	// EncodeBiome encodes the biome into an int value that is used to identify the biome over the network.
	EncodeBiome() int
}

// biomesMu guards biomes, biomeByName, biomeRevision and maxVanillaBiomeID. It must not be held while calling methods of
// a Biome, as those may look up other biomes.
var biomesMu sync.RWMutex

// biomes holds a map of id => Biome to be used for looking up the biome by an ID. It is registered
// to when calling RegisterBiome.
var biomes = map[int]Biome{}

var biomeByName = map[string]Biome{}

// RegisterBiome registers a biome to the map so that it can be saved and loaded with the world.
func RegisterBiome(b Biome) {
	id, name := b.EncodeBiome(), b.String()

	biomesMu.Lock()
	defer biomesMu.Unlock()
	if _, ok := biomes[id]; ok {
		panic("cannot register the same biome (" + name + ") twice")
	}
	biomes[id] = b
	biomeByName[name] = b
	biomeRevision++
	biomeDefinitions.Store(nil)
}

// BiomeByID looks up a biome by the ID and returns it if found.
func BiomeByID(id int) (Biome, bool) {
	biomesMu.RLock()
	defer biomesMu.RUnlock()
	e, ok := biomes[id]
	return e, ok
}

// BiomeByName looks up a biome by the name and returns it if found.
func BiomeByName(name string) (Biome, bool) {
	biomesMu.RLock()
	defer biomesMu.RUnlock()
	e, ok := biomeByName[name]
	return e, ok
}

// Biomes returns a slice of all registered biomes.
func Biomes() []Biome {
	biomesMu.RLock()
	defer biomesMu.RUnlock()
	bs := make([]Biome, 0, len(biomes))
	for _, b := range biomes {
		bs = append(bs, b)
	}
	return bs
}

// ocean returns the ocean biome, or an unknown biome if no biome is registered.
func ocean() Biome {
	if o, ok := BiomeByID(0); ok {
		return o
	}
	return unknownBiome{}
}

// unknownBiome is returned in place of a Biome that is not registered. It encodes back to the ID it was read from.
type unknownBiome struct {
	id int
}

func (unknownBiome) Temperature() float64    { return 0.5 }
func (unknownBiome) Rainfall() float64       { return 0 }
func (unknownBiome) Depth() float64          { return 0.1 }
func (unknownBiome) Scale() float64          { return 0.1 }
func (unknownBiome) WaterColour() color.RGBA { return color.RGBA{R: 0x44, G: 0xaf, B: 0xf5, A: 0xff} }
func (unknownBiome) Tags() []string          { return nil }
func (unknownBiome) String() string          { return "unknown" }
func (b unknownBiome) EncodeBiome() int      { return b.id }
