package world

import (
	"slices"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/go-gl/mathgl/mgl64"
)

// loaderTestViewer calls onChunk while the first chunk is shown to it.
type loaderTestViewer struct {
	NopViewer
	onChunk func()
}

func (v *loaderTestViewer) ViewChunk(ChunkPos, Dimension, map[cube.Pos]Block, *chunk.Chunk) {
	if f := v.onChunk; f != nil {
		v.onChunk = nil
		f()
	}
}

// mustRun runs f on the owner of w, failing the test if the owner is deadlocked.
func mustRun(t *testing.T, w *World, f func(tx *Tx)) {
	t.Helper()
	if err := w.Do(f).Wait(testContext(t)); err != nil {
		t.Fatalf("run transaction: %v", err)
	}
}

// waitForWorld waits until cond, called on the owner of w, returns true.
func waitForWorld(t *testing.T, w *World, msg string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Second * 5); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		var ok bool
		if mustRun(t, w, func(*Tx) { ok = cond() }); ok {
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
	waitForWorld(t, w1, "closed loader still views its old world", func() bool {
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
	waitForWorld(t, w, "loader did not receive every chunk in the world exactly once", func() bool {
		for _, c := range w.chunks {
			if len(c.loaders) != 1 {
				return false
			}
		}
		return len(w.chunks) == 9
	})
	_ = w.Close()
}

// TestLoaderClosedByViewer checks that a Loader closed while a chunk is being shown to its Viewer is not left behind in
// that chunk.
func TestLoaderClosedByViewer(t *testing.T) {
	w := New()
	v := &loaderTestViewer{}
	l := NewLoader(0, w, v)
	mustRun(t, w, func(tx *Tx) {
		tx.chunk(ChunkPos{})
		v.onChunk = func() { l.Close(tx) }
		l.Load(tx, 1)
		if viewedBy(w, l) {
			t.Error("closed loader still views the world")
		}
	})
	_ = w.Close()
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
	waitForWorld(t, w, "loader did not load the chunk again", func() bool {
		c, ok := l.Chunk(ChunkPos{})
		return ok && w.chunks[ChunkPos{}] == c
	})
}
