package entity

import (
	"slices"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

// TestItemMergeAcrossChunks verifies that partial stacks merge across a chunk border while full stacks are left alone.
func TestItemMergeAcrossChunks(t *testing.T) {
	if got, want := tickItems(t, nil, 64, 40, 30), []int{6, 64, 64}; !slices.Equal(got, want) {
		t.Fatalf("stack counts after merging = %v, want %v", got, want)
	}
}

// TestFullItemCollected verifies that full stacks are collected by custom entity types, also if surrounded by others.
func TestFullItemCollected(t *testing.T) {
	var collected int
	if got := tickItems(t, &collected, 64, 64, 64); len(got) != 0 || collected != 192 {
		t.Fatalf("collected %d items with stacks %v left, want 192 with none left", collected, got)
	}
}

// tickItems ticks item stacks with the counts passed, spread over a chunk border, and returns the sorted counts of the
// stacks left. If collected is not nil, a collector that adds to it is spawned after the items.
func tickItems(t *testing.T, collected *int, counts ...int) []int {
	w := world.Config{Synchronous: true, Entities: DefaultRegistry}.New()
	defer w.Close()

	mustDo(t, w, func(tx *world.Tx) {
		for i, count := range counts {
			opts := world.EntitySpawnOpts{Position: mgl64.Vec3{15.7 + float64(i)*0.2, 64, 8}}
			tx.AddEntity(NewItemPickupDelay(opts, item.NewStack(item.Stick{}, count), time.Second/20))
		}
		if collected != nil {
			opts := world.EntitySpawnOpts{Position: mgl64.Vec3{16, 64, 8}}
			tx.AddEntity(opts.New(testCollectorType{collected: collected}, StationaryBehaviourConfig{}))
		}
	})
	for range 3 {
		w.AdvanceTick()
	}

	var left []int
	mustDo(t, w, func(tx *world.Tx) {
		for e := range tx.Entities() {
			if e.H().Type() == ItemType {
				left = append(left, e.(*Ent).Behaviour().(*ItemBehaviour).Item().Count())
			}
		}
	})
	slices.Sort(left)
	return left
}

// testCollectorType is an entity type sharing most of its implementation with items, but opening as a Collector.
type testCollectorType struct {
	itemType
	collected *int
}

func (t testCollectorType) Open(tx *world.Tx, handle *world.EntityHandle, data *world.EntityData) world.Entity {
	return &testCollector{Ent: Open(tx, handle, data), collected: t.collected}
}

func (testCollectorType) EncodeEntity() string { return "dragonfly:test_collector" }
func (testCollectorType) EncodeNBT(*world.EntityData) map[string]any {
	return map[string]any{}
}

type testCollector struct {
	*Ent
	collected *int
}

func (c *testCollector) Collect(s item.Stack) (int, bool) {
	*c.collected += s.Count()
	return s.Count(), true
}
