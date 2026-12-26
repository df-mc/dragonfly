package world

import (
	"encoding/binary"
	"slices"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var (
	// maxVanillaBiomeID is the highest ID used by vanilla biomes.
	maxVanillaBiomeID int
	// biomeDefinitions holds the encoded biomes, or nil if a biome was registered since they were last encoded. It is
	// only stored to while biomesMu is locked.
	biomeDefinitions atomic.Pointer[biomeDefinitionList]
)

// biomeDefinitionList holds the values returned by BiomeDefinitions.
type biomeDefinitionList struct {
	definitions []protocol.BiomeDefinition
	strings     []string
}

// finaliseBiomeRegistry is called after all vanilla biomes have been registered.
// It sets maxVanillaBiomeID to the highest ID found among them.
// noinspection GoUnusedFunction
//
//lint:ignore U1000 Function is used through compiler directives.
func finaliseBiomeRegistry() {
	biomesMu.Lock()
	defer biomesMu.Unlock()
	for _, b := range biomes {
		id := b.EncodeBiome()
		if id > maxVanillaBiomeID {
			maxVanillaBiomeID = id
		}
	}
	biomeDefinitions.Store(nil)
}

// BiomeDefinitions returns the list of biome definitions along with the associated StringList.
func BiomeDefinitions() ([]protocol.BiomeDefinition, []string) {
	list := loadBiomeDefinitions()
	definitions := slices.Clone(list.definitions)
	for i := range definitions {
		tags, _ := definitions[i].Tags.Value()
		definitions[i].Tags = protocol.Option(slices.Clone(tags))
	}
	return definitions, slices.Clone(list.strings)
}

// loadBiomeDefinitions returns the cached biome definitions, encoding them first if needed.
func loadBiomeDefinitions() *biomeDefinitionList {
	if list := biomeDefinitions.Load(); list != nil {
		return list
	}
	biomesMu.Lock()
	defer biomesMu.Unlock()

	list := biomeDefinitions.Load()
	if list == nil {
		list = encodeBiomeDefinitions()
		biomeDefinitions.Store(list)
	}
	return list
}

// encodeBiomeDefinitions encodes all registered biomes. biomesMu must be held by the caller.
func encodeBiomeDefinitions() *biomeDefinitionList {
	var (
		internedStrings     []string
		internedStringIndex = make(map[string]int)
	)

	intern := func(s string) int {
		if index, exists := internedStringIndex[s]; exists {
			return index
		}
		index := len(internedStrings)
		internedStrings = append(internedStrings, s)
		internedStringIndex[s] = index
		return index
	}

	ids := make([]int, 0, len(biomes))
	for id := range biomes {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	for _, id := range ids {
		intern(biomes[id].String())
	}

	encodedBiomes := make([]protocol.BiomeDefinition, 0, len(biomes))
	for _, id := range ids {
		b := biomes[id]
		nameIndex := intern(b.String())
		tags := b.Tags()
		tagIndices := make([]uint16, len(tags))
		for i, tag := range tags {
			tagIndices[i] = uint16(intern(tag))
		}

		var biomeID int16 = -1
		if id > maxVanillaBiomeID {
			biomeID = int16(id)
		}

		def := protocol.BiomeDefinition{
			NameIndex:   int16(nameIndex),
			BiomeID:     biomeID,
			Temperature: float32(b.Temperature()),
			Downfall:    float32(b.Rainfall()),
			Depth:       float32(b.Depth()),
			Scale:       float32(b.Scale()),
			MapWaterColour: int32(binary.BigEndian.Uint32([]byte{
				b.WaterColour().A,
				b.WaterColour().R,
				b.WaterColour().G,
				b.WaterColour().B,
			})),
			Rain: b.Rainfall() > 0,
			Tags: protocol.Option[[]uint16](tagIndices),
		}

		encodedBiomes = append(encodedBiomes, def)
	}

	return &biomeDefinitionList{definitions: encodedBiomes, strings: internedStrings}
}
