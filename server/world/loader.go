package world

import (
	"maps"
	"math"
	"slices"
	"sync"

	"github.com/go-gl/mathgl/mgl64"
)

// Loader implements the loading of the world. A loader can typically be moved around the world to load
// different parts of the world. An example usage is the player, which uses a loader to load chunks around it
// so that it can view them.
type Loader struct {
	r      int
	w      *World
	viewer Viewer

	mu        sync.RWMutex
	pos       ChunkPos
	loadQueue []ChunkPos
	loaded    map[ChunkPos]*Column
	pending   map[ChunkPos]struct{}

	closed bool
}

// NewLoader creates a new loader using the chunk radius passed. Chunks beyond this radius from the position
// of the loader will never be loaded.
// The Viewer passed will handle the loading of chunks, including the viewing of entities that were loaded in
// those chunks.
func NewLoader(chunkRadius int, world *World, v Viewer) *Loader {
	l := &Loader{r: chunkRadius, loaded: make(map[ChunkPos]*Column), pending: make(map[ChunkPos]struct{}), viewer: v}
	l.world(world)
	world.showWorld(v)
	return l
}

// World returns the World that the Loader is in, or nil if the Loader was closed.
func (l *Loader) World() *World {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.w
}

// ChangeWorld changes the World of the Loader. The currently loaded chunks are reset and any future loading
// is done from the new World. The Tx passed must be a transaction of the new World. ChangeWorld does nothing if the
// Loader was closed.
func (l *Loader) ChangeWorld(tx *Tx, new *World) {
	// An earlier departure from this World may not have run yet. It must not leave
	// l in any chunk: an entity crossing from such a chunk into one that l loaded
	// again would not be shown. Viewers called below may load chunks from new, so it
	// must be done first.
	new.removeLoader(tx, l)

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	old, left, viewer := l.w, slices.Collect(maps.Keys(l.loaded)), l.viewer
	clear(l.loaded)
	clear(l.pending)
	old.removeWorldViewer(l)
	l.world(new)
	// Viewers may lock l.mu while they are called below.
	l.mu.Unlock()

	new.showWorld(viewer)

	old.Do(func(tx *Tx) {
		if l.World() == old {
			// The return already removed l from all chunks.
			return
		}
		l.leave(tx, left)
	})
}

// ChangeRadius changes the maximum chunk radius of the Loader. ChangeRadius does nothing if the Loader was closed or is
// in a different World than the Tx passed.
func (l *Loader) ChangeRadius(tx *Tx, new int) {
	w := tx.World()

	l.mu.Lock()
	if !l.in(w) || new == l.r {
		l.mu.Unlock()
		return
	}
	l.r = new
	evicted := l.evictUnused()
	l.populateLoadQueue()
	l.mu.Unlock()

	l.leave(tx, evicted)
}

// Move moves the loader to the position passed. The position is translated to a chunk position to load. Move does
// nothing if the Loader was closed or is in a different World than the Tx passed.
func (l *Loader) Move(tx *Tx, pos mgl64.Vec3) {
	w, chunkPos := tx.World(), chunkPosFromVec3(pos)

	l.mu.Lock()
	if !l.in(w) || chunkPos == l.pos {
		l.mu.Unlock()
		return
	}
	l.pos = chunkPos
	evicted := l.evictUnused()
	l.populateLoadQueue()
	l.mu.Unlock()

	l.leave(tx, evicted)
}

// Load queues up to n chunks around the loader's centre, from the middle outwards, to be loaded in
// the background. The Viewer's ViewChunk is called for each chunk once ready, which may be after Load
// returns. Load does nothing for n <= 0, or if the Loader was closed or is in a different World than
// the Tx passed.
func (l *Loader) Load(tx *Tx, n int) {
	w := tx.World()
	for i := 0; i < n; i++ {
		l.mu.Lock()
		if !l.in(w) || len(l.loadQueue) == 0 {
			l.mu.Unlock()
			return
		}
		pos := l.loadQueue[0]
		l.pending[pos] = struct{}{}

		// Shift the first element from the load queue off so that we can take a new one during the next
		// iteration.
		l.loadQueue = l.loadQueue[1:]
		l.mu.Unlock()

		if !w.loadChunkAsync(tx, pos, func(tx2 *Tx, col *Column) {
			l.viewChunk(tx2, pos, col)
		}) {
			l.mu.Lock()
			if l.in(w) {
				delete(l.pending, pos)
				l.queueLoad(pos)
			}
			l.mu.Unlock()
		}
	}
}

// viewChunk passes a loaded chunk to the Loader's Viewer. If the chunk failed
// to load, it is queued to be loaded again.
func (l *Loader) viewChunk(tx *Tx, pos ChunkPos, c *Column) {
	w := tx.World()
	viewer, ok := l.recordChunk(w, pos, c)
	if !ok {
		return
	}
	// l.mu must not be held here: Viewers may use the Loader or load other chunks.
	viewer.ViewChunk(pos, w.Dimension(), c.BlockEntities, c.Chunk)
	if !l.chunkStale(w, pos, c) {
		w.addViewer(tx, c, l, viewer)
		if !l.chunkStale(w, pos, c) {
			return
		}
		w.removeViewer(tx, pos, l)
	}
	if cur := l.World(); cur != nil && cur != w {
		// The Viewer may have been shown the chunk at pos in cur first, which the chunk of w then replaced.
		cur.Do(func(tx *Tx) { l.reload(tx, pos) })
	}
}

// chunkStale checks if the Loader left chunk c of World w since recordChunk recorded it.
func (l *Loader) chunkStale(w *World, pos ChunkPos, c *Column) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return !l.in(w) || l.loaded[pos] != c
}

// reload queues the chunk at pos to be loaded and shown to the Viewer again if it is currently loaded.
func (l *Loader) reload(tx *Tx, pos ChunkPos) {
	w := tx.World()

	l.mu.Lock()
	if _, ok := l.loaded[pos]; !ok || !l.in(w) {
		l.mu.Unlock()
		return
	}
	delete(l.loaded, pos)
	l.queueLoad(pos)
	l.mu.Unlock()

	l.leave(tx, []ChunkPos{pos})
}

// recordChunk records a chunk of World w as loaded and returns the Viewer to show it to. It returns false if the chunk
// should not be shown.
func (l *Loader) recordChunk(w *World, pos ChunkPos, c *Column) (Viewer, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.in(w) {
		return nil, false
	}
	delete(l.pending, pos)
	if c == nil {
		l.queueLoad(pos)
		return nil, false
	}
	if _, ok := l.loaded[pos]; ok || !l.withinLoadRadius(pos) {
		return nil, false
	}
	l.loaded[pos] = c
	return l.viewer, true
}

// Chunk attempts to return a chunk at the given ChunkPos. If the chunk is not loaded, the second return value will
// be false.
func (l *Loader) Chunk(pos ChunkPos) (*Column, bool) {
	l.mu.RLock()
	c, ok := l.loaded[pos]
	l.mu.RUnlock()
	return c, ok
}

// Close closes the loader. It unloads all chunks currently loaded for the viewer, and hides all entities that
// are currently shown to it. If the Loader is in a different World than the Tx passed, this happens in the
// background. Closing a Loader more than once has no effect.
func (l *Loader) Close(tx *Tx) {
	w := tx.World()

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	old, left := l.w, slices.Collect(maps.Keys(l.loaded))
	l.closed, l.w, l.viewer = true, nil, nil
	l.loadQueue = nil
	clear(l.loaded)
	clear(l.pending)
	old.removeWorldViewer(l)
	l.mu.Unlock()

	if old == w {
		l.leave(tx, left)
		return
	}
	// If old is already closing, removeDepartedLoaders removes l instead.
	old.Do(func(tx *Tx) { l.leave(tx, left) })
}

// world sets the loader's world, adds them to the world's viewer list, then starts populating the load queue.
// This is only here to get rid of duplicated code, ChangeWorld should be used instead of this.
func (l *Loader) world(new *World) {
	l.w = new
	l.w.addWorldViewer(l, l.viewer)
	l.populateLoadQueue()
}

// in checks if the Loader is open and in World w. l.mu must be held.
func (l *Loader) in(w *World) bool {
	return !l.closed && l.w == w
}

// leave removes the Loader from the chunks passed, which must be in the World of tx. l.mu must not be held.
func (l *Loader) leave(tx *Tx, chunks []ChunkPos) {
	for _, pos := range chunks {
		tx.World().removeViewer(tx, pos, l)
	}
}

// evictUnused gets rid of chunks in the loaded map which are no longer within the chunk radius of the loader. It
// returns their positions, which the Loader must leave once l.mu is released.
func (l *Loader) evictUnused() []ChunkPos {
	var evicted []ChunkPos
	for pos := range l.loaded {
		if !l.withinLoadRadius(pos) {
			delete(l.loaded, pos)
			evicted = append(evicted, pos)
		}
	}
	return evicted
}

// withinLoadRadius checks if a chunk position is within the Loader's radius.
func (l *Loader) withinLoadRadius(pos ChunkPos) bool {
	return chunkDistance(pos, l.pos) <= int32(l.r)
}

// chunkDistance returns the rounded distance between two chunk positions.
func chunkDistance(a, b ChunkPos) int32 {
	diffX, diffZ := float64(a[0])-float64(b[0]), float64(a[1])-float64(b[1])
	return int32(math.Round(math.Sqrt(diffX*diffX + diffZ*diffZ)))
}

// queueLoad adds pos back to the load queue, unless it is already loaded,
// queued, or no longer within the radius of the Loader.
func (l *Loader) queueLoad(pos ChunkPos) {
	if l.closed || !l.withinLoadRadius(pos) {
		return
	}
	if _, ok := l.loaded[pos]; ok {
		return
	}
	if _, ok := l.pending[pos]; ok {
		return
	}
	for _, queued := range l.loadQueue {
		if queued == pos {
			return
		}
	}
	l.loadQueue = append(l.loadQueue, pos)
}

// populateLoadQueue populates the load queue of the loader. This method is called once to create the order in
// which chunks around the position the loader is now in should be loaded. Chunks are ordered to be loaded
// from the middle outwards.
func (l *Loader) populateLoadQueue() {
	// We'll first load the chunk positions to load in a map indexed by the distance to the centre (basically,
	// what precedence it should have), and put them in the loadQueue in that order.
	queue := map[int32][]ChunkPos{}

	r := int32(l.r)
	for x := -r; x <= r; x++ {
		for z := -r; z <= r; z++ {
			pos := ChunkPos{x + l.pos[0], z + l.pos[1]}
			dist := chunkDistance(pos, l.pos)
			if dist > r {
				// The chunk was outside the chunk radius.
				continue
			}
			if _, ok := l.loaded[pos]; ok {
				// The chunk was already loaded, so we don't need to do anything.
				continue
			}
			if _, ok := l.pending[pos]; ok {
				// The chunk is already queued to be loaded.
				continue
			}
			queue[dist] = append(queue[dist], pos)
		}
	}

	l.loadQueue = l.loadQueue[:0]
	for i := int32(0); i <= r; i++ {
		l.loadQueue = append(l.loadQueue, queue[i]...)
	}
}
