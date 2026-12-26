package world

import (
	"sync"
	"testing"
	"time"
)

// nestedBiome is a Biome that looks up and registers other biomes in its methods.
type nestedBiome struct {
	unknownBiome
	register func()
}

func (b nestedBiome) Tags() []string {
	_, _ = BiomeByID(0)
	b.register()
	return nil
}

// TestBiomeDefinitionsNested checks that a Biome may use the biome registry while it is encoded, and that a biome
// registered in the meantime is not missed.
func TestBiomeDefinitionsNested(t *testing.T) {
	id := 1000 + len(Biomes())
	RegisterBiome(nestedBiome{unknownBiome: unknownBiome{id: id}, register: sync.OnceFunc(func() {
		RegisterBiome(unknownBiome{id: id + 1})
	})})

	done := make(chan struct{})
	go func() {
		defer close(done)
		BiomeDefinitions()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("BiomeDefinitions deadlocked")
	}
	if definitions, _ := BiomeDefinitions(); len(definitions) != len(Biomes()) {
		t.Fatalf("expected %v biome definitions, got %v", len(Biomes()), len(definitions))
	}
}
