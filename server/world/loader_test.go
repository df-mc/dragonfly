package world

import (
	"slices"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/go-gl/mathgl/mgl64"
)

// loaderTestViewer calls each of its hooks once, during the first matching call to the Viewer.
type loaderTestViewer struct {
	NopViewer
	onChunk, onEntity, onTime func()

	// dim is the Dimension of the last chunk shown, entityCalls the number of times an entity was shown or hidden.
	dim         Dimension
	entityCalls int
}

func callOnce(hook *func()) {
	if f := *hook; f != nil {
		*hook = nil
		f()
	}
}

func (v *loaderTestViewer) ViewChunk(_ ChunkPos, dim Dimension, _ map[cube.Pos]Block, _ *chunk.Chunk) {
	callOnce(&v.onChunk)
	v.dim = dim
}

func (v *loaderTestViewer) ViewEntity(Entity) {
	v.entityCalls++
	callOnce(&v.onEntity)
}

func (v *loaderTestViewer) HideEntity(Entity) { v.entityCalls++ }
func (v *loaderTestViewer) ViewTime(int)      { callOnce(&v.onTime) }

// mustRun runs f on the owner of w, failing the test if the owner is deadlocked.
func mustRun(t *testing.T, w *World, f func(tx *Tx)) {
	t.Helper()
	if err := w.Do(f).Wait(testContext(t)); err != nil {
		t.Fatalf("run transaction: %v", err)
	}
}

// waitForWorld waits until cond, called on the owner of w, returns true.
func waitForWorld(t *testing.T, w *World, msg string, cond func(tx *Tx) bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Second * 5); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		var ok bool
		if mustRun(t, w, func(tx *Tx) { ok = cond(tx) }); ok {
			return
		}
	}
	t.Fatal(msg)
}

// viewedBy reports whether l is still registered anywhere in w.
func viewedBy(w *World, l *Loader) bool {
	_, loaders := w.allViewers()
	for _, c := range w.chunks {
		loaders = append(loaders, c.loaders...)
	}
	return slices.Contains(loaders, l)
}

// TestLoaderUsedFromOtherWorld checks that a Loader leaves both worlds untouched when used with a transaction of a
// World it is not in, and that closing it there, with loads still in flight, removes it from its own World.
func TestLoaderUsedFromOtherWorld(t *testing.T) {
	w1, w2 := New(), New()
	defer w1.Close()
	defer w2.Close()

	l := NewLoader(4, w1, NopViewer{})
	mustRun(t, w1, func(tx *Tx) {
		tx.AddEntity(EntitySpawnOpts{}.New(taskTestEntityType{}, taskTestEntityConfig{}))
		l.Load(tx, 100)
	})
	mustRun(t, w2, func(tx *Tx) {
		l.Move(tx, mgl64.Vec3{1000, 0, 1000})
		l.ChangeRadius(tx, 0)
		l.Load(tx, 100)
		if _, ok := l.Chunk(ChunkPos{}); !ok {
			t.Error("loader evicted a chunk through the transaction of another world")
		}
		if len(w2.chunkRequests) != 0 || len(w2.chunks) != 0 {
			t.Error("loader requested chunks from a world it is not in")
		}
		l.Close(tx)
		l.Close(tx)
		l.ChangeWorld(tx, w2)
		if viewedBy(w2, l) {
			t.Error("closed loader entered a new world")
		}
	})
	waitForWorld(t, w1, "closed loader still views its old world", func(*Tx) bool {
		return len(w1.chunkRequests) == 0 && !viewedBy(w1, l)
	})
}

// TestLoaderViewerReadsPendingChunk checks that a Viewer reading a block in a chunk requested by the same Loader does
// not deadlock the world.
func TestLoaderViewerReadsPendingChunk(t *testing.T) {
	w := New()
	v := &loaderTestViewer{}
	l := NewLoader(1, w, v)
	mustRun(t, w, func(tx *Tx) {
		// A loaded chunk is shown to the viewer from within Load, when the chunk at the centre is still pending.
		tx.chunk(ChunkPos{1, 0})
		v.onChunk = func() {
			if _, ok := w.chunkRequests[ChunkPos{}]; !ok {
				t.Error("chunk read by the viewer is not pending")
			}
			tx.chunk(ChunkPos{})
			if _, ok := l.Chunk(ChunkPos{}); ok {
				t.Error("reading a chunk called the loader waiting for it inline")
			}
		}
		l.Load(tx, 9)
	})
	waitForWorld(t, w, "loader did not receive every chunk in the world exactly once", func(*Tx) bool {
		for _, c := range w.chunks {
			if len(c.loaders) != 1 {
				return false
			}
		}
		return len(w.chunks) == 9
	})
	_ = w.Close()
}

// TestLoaderClosedByViewer checks that a Loader closed while a chunk or entity is being shown to its Viewer is not left
// behind in that chunk, and that its Viewer is not called for any other entity.
func TestLoaderClosedByViewer(t *testing.T) {
	for name, hook := range map[string]func(v *loaderTestViewer) *func(){
		"ViewChunk":  func(v *loaderTestViewer) *func() { return &v.onChunk },
		"ViewEntity": func(v *loaderTestViewer) *func() { return &v.onEntity },
	} {
		t.Run(name, func(t *testing.T) {
			w := New()
			v := &loaderTestViewer{}
			l := NewLoader(0, w, v)
			mustRun(t, w, func(tx *Tx) {
				for range 2 {
					tx.AddEntity(EntitySpawnOpts{}.New(taskTestEntityType{}, taskTestEntityConfig{}))
				}
				*hook(v) = func() {
					l.Close(tx)
					v.entityCalls = 0
				}
				l.Load(tx, 1)
				if viewedBy(w, l) {
					t.Error("closed loader still views the world")
				}
				if v.entityCalls != 0 {
					t.Errorf("viewer of a closed loader was called for entities %v times", v.entityCalls)
				}
			})
			_ = w.Close()
		})
	}
}

// TestLoaderUsedByViewer checks that chunks loaded by a Viewer from within a call by its Loader have the Loader
// registered exactly once.
func TestLoaderUsedByViewer(t *testing.T) {
	w1, w2 := Config{Synchronous: true}.New(), Config{Synchronous: true}.New()
	defer w1.Close()
	defer w2.Close()

	v := &loaderTestViewer{}
	l := NewLoader(0, w1, v)
	mustRun(t, w1, func(tx *Tx) {
		v.onChunk = func() {
			l.Move(tx, mgl64.Vec3{1000, 0, 1000})
			l.Move(tx, mgl64.Vec3{})
			l.Load(tx, 1)
		}
		l.Load(tx, 1)
		if n := len(w1.chunks[ChunkPos{}].loaders); n != 1 {
			t.Errorf("loader registered %v times after reloading a chunk in ViewChunk, want 1", n)
		}
	})
	mustRun(t, w2, func(tx *Tx) {
		v.onTime = func() { l.Load(tx, 1) }
		l.ChangeWorld(tx, w2)
		if n := len(w2.chunks[ChunkPos{}].loaders); n != 1 {
			t.Errorf("loader registered %v times after loading a chunk in ViewTime, want 1", n)
		}
	})
}

// TestLoaderLateChunkAfterWorldSwitch checks that a chunk of the old World shown after the chunk at the same position in
// the new World does not remain visible.
func TestLoaderLateChunkAfterWorldSwitch(t *testing.T) {
	w1, w2 := New(), Config{Dim: Nether}.New()
	defer w1.Close()
	defer w2.Close()

	v := &loaderTestViewer{}
	l := NewLoader(0, w1, v)
	mustRun(t, w1, func(tx *Tx) {
		tx.chunk(ChunkPos{})
		v.onChunk = func() {
			mustRun(t, w2, func(tx *Tx) {
				tx.chunk(ChunkPos{})
				l.ChangeWorld(tx, w2)
				l.Load(tx, 1)
				if v.dim != Nether {
					t.Error("chunk of the new world was not shown")
				}
			})
		}
		l.Load(tx, 1)
	})
	waitForWorld(t, w2, "chunk of the old world remained visible", func(tx *Tx) bool {
		l.Load(tx, 1)
		return v.dim == Nether
	})
}

// TestLoaderChunkUnloadedBeforeDelivery checks that a Loader does not receive a chunk that was unloaded after a block
// read added it to the world, and that it may load the chunk again.
func TestLoaderChunkUnloadedBeforeDelivery(t *testing.T) {
	w := New()
	defer w.Close()

	l := NewLoader(0, w, NopViewer{})
	mustRun(t, w, func(tx *Tx) {
		l.Load(tx, 1)
		tx.chunk(ChunkPos{})
		w.closeUnusedChunks(tx)
	})
	mustRun(t, w, func(tx *Tx) {
		if c, ok := l.Chunk(ChunkPos{}); ok && w.chunks[ChunkPos{}] != c {
			t.Error("loader holds a chunk that is no longer in the world")
		}
		l.Load(tx, 1)
	})
	waitForWorld(t, w, "loader did not load the chunk again", func(*Tx) bool {
		c, ok := l.Chunk(ChunkPos{})
		return ok && w.chunks[ChunkPos{}] == c
	})
}
