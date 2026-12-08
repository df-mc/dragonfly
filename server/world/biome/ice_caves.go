package biome

import "image/color"

// IceCaves ...
type IceCaves struct{}

// Temperature ...
func (IceCaves) Temperature() float64 {
	return 0
}

// Rainfall ...
func (IceCaves) Rainfall() float64 {
	return 0
}

// Depth ...
func (IceCaves) Depth() float64 {
	return 0.1
}

// Scale ...
func (IceCaves) Scale() float64 {
	return 0.2
}

// WaterColour ...
func (IceCaves) WaterColour() color.RGBA {
	return color.RGBA{R: 0x60, G: 0xb7, B: 0xff, A: 0xa6}
}

// Tags ...
func (IceCaves) Tags() []string {
	return []string{"caves", "frozen", "hosted_ores", "ice_caves", "intrusive_deposits", "monster", "no_dirt", "no_glow_lichen", "no_granite", "overworld", "spawns_cold_variant_farm_animals", "spawns_cold_variant_frogs"}
}

// String ...
func (IceCaves) String() string {
	return "ice_caves"
}

// EncodeBiome ...
func (IceCaves) EncodeBiome() int {
	return 196
}
