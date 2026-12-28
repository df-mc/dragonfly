package world_test

import (
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/customblock"
	"github.com/df-mc/dragonfly/server/world"
)

type registryTestBlock struct {
	block.Air
	encodes int
}

func (b *registryTestBlock) EncodeBlock() (string, map[string]any) {
	b.encodes++
	return "test:ordered", map[string]any{"value": int32(1)}
}

func (*registryTestBlock) Hash() (uint64, uint64)             { return 1 << 40, 0 }
func (*registryTestBlock) Properties() customblock.Properties { return customblock.Properties{} }

func TestBlockRegistryFinalize(t *testing.T) {
	r := world.NewBlockRegistry().(*world.BasicBlockRegistry)
	state := func(v int32) world.BlockState {
		return world.BlockState{Name: "test:ordered", Properties: map[string]any{"value": v}}
	}
	b := &registryTestBlock{}
	r.RegisterBlockState(state(3))
	r.RegisterBlock(b)
	r.RegisterBlockState(state(2))
	b.encodes = 0
	r.Finalize()
	r.Finalize()
	if b.encodes != 1 {
		t.Fatalf("Finalize encoded the custom block %d times, want 1", b.encodes)
	}
	for _, registry := range []*world.BasicBlockRegistry{r, r.Clone()} {
		id := registry.BlockRuntimeID(b)
		for i, v := range []int32{3, 1, 2} {
			s := state(v)
			rid, ok := registry.StateToRuntimeID(s.Name, s.Properties)
			if !ok || rid != id-1+uint32(i) {
				t.Fatalf("state %d got runtime ID %d, want %d", v, rid, id-1+uint32(i))
			}
			hash, ok := registry.RuntimeIDToHash(rid)
			if got, found := registry.HashToRuntimeID(hash); !ok || !found || got != rid {
				t.Fatalf("network hash %d did not round-trip runtime ID %d", hash, rid)
			}
		}
	}
}

func BenchmarkBlockRegistryFinalize(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		r := world.NewBlockRegistry()
		b.StartTimer()
		r.Finalize()
	}
}
