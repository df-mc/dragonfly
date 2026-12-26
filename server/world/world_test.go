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

// TestWorldSaveScheduledUpdates verifies that saving and closing chunks stores their scheduled updates in the order in
// which they were scheduled.
func TestWorldSaveScheduledUpdates(t *testing.T) {
	provider := columnProvider{columns: make(map[ChunkPos]*chunk.Column)}
	w := Config{Synchronous: true, Provider: provider, Blocks: scheduledTickTestRegistry()}.New()
	<-w.exec(func(tx *Tx) {
		for i := range 9 {
			pos := cube.Pos{(i % 3) * 16, 64, i}
			tx.SetBlock(pos, scheduledTickTestBlock{}, nil)
			tx.ScheduleBlockUpdate(pos, scheduledTickTestBlock{}, time.Duration(9-i)*time.Second/20)
		}
		tx.chunk(ChunkPos{3, 0}) // Not modified, so it should not be saved.
	})
	w.Save()
	saved := maps.Clone(provider.columns)
	clear(provider.columns)
	_ = w.Close()

	if len(saved) != 3 || len(provider.columns) != 3 {
		t.Errorf("Save stored %d chunks and Close stored %d, want 3", len(saved), len(provider.columns))
	}
	for pos, want := range map[ChunkPos][]int64{{0, 0}: {9, 6, 3}, {1, 0}: {8, 5, 2}, {2, 0}: {7, 4, 1}} {
		if got := savedTicks(saved[pos]); !slices.Equal(got, want) {
			t.Errorf("Save stored updates %v for chunk %v, want %v", got, pos, want)
		}
		if got := savedTicks(provider.columns[pos]); !slices.Equal(got, want) {
			t.Errorf("Close stored updates %v for chunk %v, want %v", got, pos, want)
		}
	}
}

// TestWorldCloseEntitySchedulesUpdate verifies that updates scheduled by an entity being closed are stored with chunks
// that are yet to be closed, unless a later update already exists, and that chunks with viewers are not closed.
func TestWorldCloseEntitySchedulesUpdate(t *testing.T) {
	provider := columnProvider{columns: make(map[ChunkPos]*chunk.Column)}
	w := Config{Synchronous: true, Provider: provider, Blocks: scheduledTickTestRegistry()}.New()
	defer w.Close()

	<-w.exec(func(tx *Tx) {
		for x := range 2 {
			tx.ScheduleBlockUpdate(cube.Pos{x * 16, 64}, scheduledTickTestBlock{}, time.Second/4)
			other := cube.Pos{(1 - x) * 16, 64}
			tx.AddEntity(EntitySpawnOpts{Position: mgl64.Vec3{float64(x * 16), 64}}.New(closeFuncType{f: func() {
				tx.ScheduleBlockUpdate(other, scheduledTickTestBlock{}, time.Second/10)
				tx.ScheduleBlockUpdate(other, scheduledTickTestBlock{}, time.Second/2)
			}}, testEntityConfig{}))
		}
		tx.chunk(ChunkPos{2, 0}).viewers = make([]Viewer, 1)
		w.closeUnusedChunks(tx)
	})
	if _, ok := w.chunks[ChunkPos{2, 0}]; !ok || len(w.chunks) != 1 {
		t.Errorf("%d chunks left after closing unused chunks, want only the chunk with a viewer", len(w.chunks))
	}
	got := [][]int64{savedTicks(provider.columns[ChunkPos{0, 0}]), savedTicks(provider.columns[ChunkPos{1, 0}])}
	slices.SortFunc(got, slices.Compare)
	if want := [][]int64{{5}, {5, 10}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("updates stored for the chunks = %v, want %v", got, want)
	}
}

// savedTicks returns the ticks left until every scheduled update stored in a column.
func savedTicks(col *chunk.Column) (ticks []int64) {
	for _, update := range col.ScheduledBlocks {
		ticks = append(ticks, update.Tick-col.Tick)
	}
	return ticks
}

// TestScheduledTickQueueOrder verifies that due updates run in the order they were scheduled, regardless of their target
// tick, and that updates retargeted while already due still run.
func TestScheduledTickQueueOrder(t *testing.T) {
	var (
		queue    = newScheduledTickQueue(0)
		registry BlockRegistry
		executed []int
	)
	registry = tickFuncRegistry(func(pos cube.Pos) {
		if executed = append(executed, pos[0]); len(executed) == 1 {
			queue.schedule(registry, pos, tickFuncBlock{}, time.Second/20)
			queue.retarget(registry, cube.Pos{2, 64}, tickFuncBlock{state: 1}, tickFuncBlock{})
		}
	})
	w := Config{Synchronous: true, Blocks: registry}.New()
	defer w.Close()

	<-w.exec(func(tx *Tx) {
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

// TestScheduledTickQueueRemoveChunkKeepsOrder verifies that updates left after removing a chunk, on its own or detached
// with others, all run at their exact tick, including those retargeted in the meantime.
func TestScheduledTickQueueRemoveChunkKeepsOrder(t *testing.T) {
	for _, detach := range []bool{false, true} {
		var executed []int
		registry := tickFuncRegistry(func(pos cube.Pos) { executed = append(executed, pos[2]) })
		w := Config{Synchronous: true, Blocks: registry}.New()
		defer w.Close()

		<-w.exec(func(tx *Tx) {
			queue := newScheduledTickQueue(0)
			for i := range 64 {
				// Every tick has one update, with those at even ticks in the chunk removed.
				tick := 1 + i*37%64
				pos := cube.Pos{(1 - tick%2) * 16, 64 + tick/16, tick % 16}
				tx.SetBlock(pos, tickFuncBlock{}, nil)
				queue.schedule(registry, pos, tickFuncBlock{state: 1}, time.Duration(tick)*time.Second/20)
			}
			if detach {
				queue.detachChunks([]ChunkPos{{0, 0}, {1, 0}})
			}
			for index := range maps.Clone(queue.furthestTicks) {
				queue.retarget(registry, index.pos, tickFuncBlock{state: 1}, tickFuncBlock{})
			}
			queue.removeChunk(ChunkPos{1, 0})
			queue.attachChunks()

			for tick := 1; tick <= 64; tick++ {
				executed = nil
				queue.tick(tx, int64(tick))
				if want := []int{tick % 16}[:tick%2]; !slices.Equal(executed, want) {
					t.Errorf("detach=%t: updates executed at tick %d = %v, want %v", detach, tick, executed, want)
				}
			}
			if len(queue.ticks) != 0 || len(queue.furthestTicks) != 0 || len(queue.detached) != 0 {
				t.Errorf("detach=%t: queue not empty after all ticks: %v", detach, queue)
			}
		})
	}
}

// TestEntityHandlesWithin verifies that handles are yielded across chunks without opening their entities, and that
// entities removed while iterating are skipped.
func TestEntityHandlesWithin(t *testing.T) {
	w := Config{Synchronous: true}.New()
	defer w.Close()

	state := &blockingOpenState{firstOpen: make(chan struct{}), secondOpen: make(chan struct{}), release: make(chan struct{})}
	close(state.release)

	<-w.exec(func(tx *Tx) {
		var want []*EntityHandle
		for _, x := range []float64{15.4, 15.5, 16.5, 20} {
			h := EntitySpawnOpts{Position: mgl64.Vec3{x, 4, 0}}.New(blockingOpenType{}, blockingOpenConfig{state: state})
			tx.AddEntity(h)
			want = append(want, h)
		}
		handles, opens := tx.EntityHandlesWithin(cube.Box(15, 0, -1, 17, 5, 1)), state.opens.Load()
		if got := slices.Collect(handles); !slices.Equal(got, want[:3]) {
			t.Errorf("handles within box = %v, want %v", got, want[:3])
		}
		if got := state.opens.Load(); got != opens {
			t.Errorf("EntityHandlesWithin opened %d entities, want 0", got-opens)
		}

		var got []*EntityHandle
		for h := range handles {
			if got = append(got, h); h == want[0] {
				e, _ := want[1].Entity(tx)
				tx.RemoveEntity(e)
			}
		}
		if want := []*EntityHandle{want[0], want[2]}; !slices.Equal(got, want) {
			t.Errorf("handles after removing an entity while iterating = %v, want %v", got, want)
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

// tickFuncRegistry returns a BlockRegistry with both states of a tickFuncBlock that calls f.
func tickFuncRegistry(f func(cube.Pos)) BlockRegistry {
	registry := NewBlockRegistry()
	for state := range 2 {
		b := tickFuncBlock{state: state, f: f}
		name, properties := b.EncodeBlock()
		registry.RegisterBlockState(BlockState{Name: name, Properties: properties})
		registry.RegisterBlock(b)
	}
	return registry
}

// closeFuncType is an entity type with entities that call f when closed.
type closeFuncType struct {
	testEntityType
	f func()
}

func (c closeFuncType) Open(_ *Tx, handle *EntityHandle, data *EntityData) Entity {
	return &closeFuncEntity{testEntity: testEntity{handle: handle, data: data}, f: c.f}
}

type closeFuncEntity struct {
	testEntity
	f func()
}

func (e *closeFuncEntity) Close() error {
	e.f()
	return nil
}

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
