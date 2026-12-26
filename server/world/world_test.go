package world

import (
	"context"
	"maps"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/go-gl/mathgl/mgl64"
)

// TestSynchronousWorldDo verifies that Do on a synchronous World runs the task
// on the calling goroutine and returns a completed task.
func TestSynchronousWorldDo(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	var ran bool
	task := w.Do(func(tx *Tx) { ran = true })
	if !ran {
		t.Fatal("expected task to have run when Do returned")
	}
	select {
	case <-task.Done():
	default:
		t.Fatal("expected task returned by Do to be done when Do returned")
	}
}

// TestSynchronousWorldAdvanceTick verifies that a synchronous World does not
// tick on its own and that AdvanceTick advances the current tick exactly once
// per call, even without any viewers.
func TestSynchronousWorldAdvanceTick(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	current := func() int64 {
		w.set.Lock()
		defer w.set.Unlock()
		return w.set.CurrentTick
	}
	start := current()
	time.Sleep(time.Second / 10)
	if got := current(); got != start {
		t.Fatalf("expected no automatic ticking, tick advanced from %v to %v", start, got)
	}
	for range 5 {
		w.AdvanceTick()
	}
	if got := current(); got != start+5 {
		t.Fatalf("expected current tick %v after 5 AdvanceTick calls, got %v", start+5, got)
	}
}

func TestSynchronousEntityDoCanRemoveEntity(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	h := EntitySpawnOpts{Position: mgl64.Vec3{0, 4, 0}}.New(testEntityType{}, testEntityConfig{})
	<-w.exec(func(tx *Tx) {
		tx.AddEntity(h)
	})

	task := h.Do(func(tx *Tx, e Entity) {
		tx.RemoveEntity(e)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	if err := task.Wait(ctx); err != nil {
		t.Fatalf("entity Do self-removal did not complete: %v", err)
	}
}

func TestSynchronousEntityDoWaitsForAddEntityToFinish(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	state := &blockingOpenState{
		firstOpen:  make(chan struct{}),
		secondOpen: make(chan struct{}),
		release:    make(chan struct{}),
	}
	h := EntitySpawnOpts{}.New(blockingOpenType{}, blockingOpenConfig{state: state})
	task := h.Do(func(*Tx, Entity) {})
	added := make(chan struct{})
	go func() {
		w.Do(func(tx *Tx) { tx.AddEntity(h) })
		close(added)
	}()
	<-state.firstOpen

	premature := false
	select {
	case <-state.secondOpen:
		premature = true
	case <-time.After(time.Millisecond * 50):
	}
	close(state.release)
	<-added
	if err := task.Wait(context.Background()); err != nil {
		t.Fatalf("entity Do failed: %v", err)
	}
	if premature {
		t.Fatal("entity callback opened before AddEntity completed")
	}
}

func TestSynchronousAdvanceTickTicksViewerlessEntities(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	h := EntitySpawnOpts{Position: mgl64.Vec3{0, 4, 0}}.New(testEntityType{}, testEntityConfig{})
	<-w.exec(func(tx *Tx) {
		tx.AddEntity(h)
	})

	start := h.data.Pos
	for range 3 {
		w.AdvanceTick()
	}
	if got := h.data.Pos; got == start {
		t.Fatalf("expected entity position to change after ticking, got %v", got)
	}
}

func TestSynchronousAdvanceTickTicksViewerlessBlockEntities(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	pos := cube.Pos{0, 4, 0}
	tb := &testTickerBlock{}
	<-w.exec(func(tx *Tx) {
		col := tx.chunk(chunkPosFromBlockPos(pos))
		chest, ok := tx.World().conf.Blocks.BlockByName("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
		if !ok {
			t.Fatal("expected chest block to be registered")
		}
		col.SetBlock(uint8(pos[0]), int16(pos[1]), uint8(pos[2]), 0, tx.World().conf.Blocks.BlockRuntimeID(chest))
		col.BlockEntities[pos] = tb
	})

	w.AdvanceTick()
	if tb.ticks == 0 {
		t.Fatal("expected block entity to tick")
	}
}

// TestWorldSaveScheduledUpdates verifies that saving chunks together stores the same scheduled updates, in the same
// order, as closing them one by one.
func TestWorldSaveScheduledUpdates(t *testing.T) {
	provider := columnProvider{columns: make(map[ChunkPos]*chunk.Column)}
	w := Config{Synchronous: true, Provider: provider, Blocks: scheduledTickTestRegistry()}.New()
	runWorld(w, func(tx *Tx) {
		for i, delay := range []time.Duration{6, 5, 4, 3, 2, 1} {
			pos := cube.Pos{(i % 2) * 16, 64, i}
			tx.SetBlock(pos, scheduledTickTestBlock{}, nil)
			tx.ScheduleBlockUpdate(pos, scheduledTickTestBlock{}, delay*time.Second/20)
		}
	})
	w.Save()
	saved := maps.Clone(provider.columns)
	clear(provider.columns)
	_ = w.Close()

	for pos, want := range map[ChunkPos][]int64{{0, 0}: {6, 4, 2}, {1, 0}: {5, 3, 1}} {
		for name, columns := range map[string]map[ChunkPos]*chunk.Column{"Save": saved, "Close": provider.columns} {
			var got []int64
			for _, update := range columns[pos].ScheduledBlocks {
				got = append(got, update.Tick-columns[pos].Tick)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s stored updates %v for chunk %v, want %v", name, got, pos, want)
			}
		}
	}
}

// TestScheduledTickQueueOrder verifies that due updates run in the order they were scheduled, regardless of their target
// tick, and that updates retargeted while already due still run.
func TestScheduledTickQueueOrder(t *testing.T) {
	var (
		queue    = newScheduledTickQueue(0)
		registry = NewBlockRegistry()
		executed []int
	)
	tick := func(pos cube.Pos) {
		if executed = append(executed, pos[0]); len(executed) == 1 {
			queue.schedule(registry, pos, tickFuncBlock{}, time.Second/20)
			queue.retarget(registry, cube.Pos{2, 64}, tickFuncBlock{state: 1}, tickFuncBlock{})
		}
	}
	for state := range 2 {
		b := tickFuncBlock{state: state, f: tick}
		name, properties := b.EncodeBlock()
		registry.RegisterBlockState(BlockState{Name: name, Properties: properties})
		registry.RegisterBlock(b)
	}
	w := Config{Synchronous: true, Blocks: registry}.New()
	defer w.Close()

	runWorld(w, func(tx *Tx) {
		for x, delay := range []time.Duration{3, 1, 2, 4} {
			b := tickFuncBlock{}
			tx.SetBlock(cube.Pos{x, 64}, b, nil)
			if x == 2 {
				b.state = 1
			}
			queue.schedule(registry, cube.Pos{x, 64}, b, delay*time.Second/20)
		}
		queue.tick(tx, 3)
		if want := []int{0, 1, 2}; !slices.Equal(executed, want) {
			t.Errorf("updates executed at tick 3 = %v, want %v", executed, want)
		}
		queue.tick(tx, 4)
		if want := []int{0, 1, 2, 3, 0}; !slices.Equal(executed, want) {
			t.Errorf("updates executed at tick 4 = %v, want %v", executed, want)
		}
	})
}

// TestEntityHandlesWithin verifies that handles are yielded across chunks without opening their entities.
func TestEntityHandlesWithin(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	state := &blockingOpenState{firstOpen: make(chan struct{}), secondOpen: make(chan struct{}), release: make(chan struct{})}
	close(state.release)

	runWorld(w, func(tx *Tx) {
		var want []*EntityHandle
		for _, x := range []float64{15.5, 16.5, 20} {
			h := EntitySpawnOpts{Position: mgl64.Vec3{x, 4, 0}}.New(blockingOpenType{}, blockingOpenConfig{state: state})
			tx.AddEntity(h)
			want = append(want, h)
		}
		opens := state.opens.Load()
		if got := slices.Collect(tx.EntityHandlesWithin(cube.Box(15, 0, -1, 17, 5, 1))); !slices.Equal(got, want[:2]) {
			t.Errorf("handles within box = %v, want %v", got, want[:2])
		}
		if got := state.opens.Load(); got != opens {
			t.Errorf("EntityHandlesWithin opened %d entities, want 0", got-opens)
		}
	})
}

// columnProvider is a Provider that records the columns stored.
type columnProvider struct {
	NopProvider
	columns map[ChunkPos]*chunk.Column
}

func (p columnProvider) StoreColumn(pos ChunkPos, _ Dimension, col *chunk.Column) error {
	p.columns[pos] = col
	return nil
}

// tickFuncBlock is a block that calls f for every scheduled tick.
type tickFuncBlock struct {
	state int
	f     func(cube.Pos)
}

func (b tickFuncBlock) EncodeBlock() (string, map[string]any) {
	return "test:tick_func", map[string]any{"state": int32(b.state)}
}
func (b tickFuncBlock) Hash() (uint64, uint64)                          { return 1 << 41, uint64(b.state) }
func (tickFuncBlock) Model() BlockModel                                 { return nil }
func (b tickFuncBlock) ScheduledTick(pos cube.Pos, _ *Tx, _ *rand.Rand) { b.f(pos) }

type testEntityConfig struct{}

func (testEntityConfig) Apply(*EntityData) {}

type testEntityType struct{}

func (testEntityType) Open(_ *Tx, handle *EntityHandle, data *EntityData) Entity {
	return &testEntity{handle: handle, data: data}
}

func (testEntityType) EncodeEntity() string {
	return "dragonfly:test_entity"
}

func (testEntityType) BBox(Entity) cube.BBox {
	return cube.Box(0, 0, 0, 1, 1, 1)
}

func (testEntityType) DecodeNBT(map[string]any, *EntityData) {}

func (testEntityType) EncodeNBT(*EntityData) map[string]any {
	return nil
}

type testEntity struct {
	handle *EntityHandle
	data   *EntityData
}

func (e *testEntity) Close() error {
	return nil
}

func (e *testEntity) H() *EntityHandle {
	return e.handle
}

func (e *testEntity) Position() mgl64.Vec3 {
	return e.data.Pos
}

func (e *testEntity) Rotation() cube.Rotation {
	return e.data.Rot
}

func (e *testEntity) Tick(*Tx, int64) {
	e.data.Pos = e.data.Pos.Add(mgl64.Vec3{0, -0.1, 0})
}

type testTickerBlock struct {
	ticks int
}

type blockingOpenState struct {
	opens      atomic.Int32
	firstOpen  chan struct{}
	secondOpen chan struct{}
	release    chan struct{}
}

type blockingOpenConfig struct {
	state *blockingOpenState
}

func (c blockingOpenConfig) Apply(data *EntityData) { data.Data = c.state }

type blockingOpenType struct{}

func (blockingOpenType) Open(_ *Tx, handle *EntityHandle, data *EntityData) Entity {
	state := data.Data.(*blockingOpenState)
	switch state.opens.Add(1) {
	case 1:
		close(state.firstOpen)
		<-state.release
	case 2:
		close(state.secondOpen)
	}
	return &testEntity{handle: handle, data: data}
}

func (blockingOpenType) EncodeEntity() string { return "dragonfly:blocking_open" }

func (blockingOpenType) BBox(Entity) cube.BBox { return cube.BBox{} }

func (blockingOpenType) DecodeNBT(map[string]any, *EntityData) {}

func (blockingOpenType) EncodeNBT(*EntityData) map[string]any { return nil }

func (*testTickerBlock) EncodeBlock() (string, map[string]any) {
	return "dragonfly:test_ticker", nil
}

func (*testTickerBlock) Hash() (uint64, uint64) {
	return 1<<32 - 1, 0
}

func (*testTickerBlock) Model() BlockModel {
	return unknownModel{}
}

func (*testTickerBlock) DecodeNBT(map[string]any) any {
	return &testTickerBlock{}
}

func (*testTickerBlock) EncodeNBT() map[string]any {
	return nil
}

func (b *testTickerBlock) Tick(int64, cube.Pos, *Tx) {
	b.ticks++
}
