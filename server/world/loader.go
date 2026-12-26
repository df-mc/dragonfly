package world

import (
	"cmp"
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
	loadHead  int // Index of the next chunk to load in loadQueue.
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
	return l
}

// World returns the World that the Loader is in.
func (l *Loader) World() *World {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.w
}

// ChangeWorld changes the World of the Loader. The currently loaded chunks are reset and any future loading
// is done from the new World. The Tx passed must be a transaction of the new World.
func (l *Loader) ChangeWorld(tx *Tx, new *World) {
	l.mu.Lock()
	old, left := l.w, l.loaded
	l.loaded = make(map[ChunkPos]*Column)
	clear(l.pending)
	old.viewerMu.Lock()
	delete(old.viewers, l)
	old.viewerMu.Unlock()
	l.world(new)
	// Viewers may lock l.mu while entities are hidden from them below.
	l.mu.Unlock()

	// An earlier departure from this World may not have run yet. It must not leave
	// l in any chunk: an entity crossing from such a chunk into one that l loaded
	// again would not be shown.
	new.removeLoader(tx, l)

	old.Do(func(tx *Tx) {
		if l.World() == old {
			// The return already removed l from all chunks.
			return
		}
		for pos := range left {
			old.removeViewer(tx, pos, l)
		}
	})
}

// ChangeRadius changes the maximum chunk radius of the Loader.
func (l *Loader) ChangeRadius(tx *Tx, new int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.r = new
	l.evictUnused(tx)
	l.populateLoadQueue()
}

// Move moves the loader to the position passed. The position is translated to a chunk position to load
func (l *Loader) Move(tx *Tx, pos mgl64.Vec3) {
	l.mu.Lock()
	defer l.mu.Unlock()

	chunkPos := chunkPosFromVec3(pos)
	if chunkPos == l.pos {
		return
	}
	l.pos = chunkPos
	l.evictUnused(tx)
	l.populateLoadQueue()
}

// Load queues up to n chunks around the loader's centre, from the middle outwards, to be loaded in
// the background. The Viewer's ViewChunk is called for each chunk once ready, which may be after Load
// returns. Load does nothing for n <= 0.
func (l *Loader) Load(tx *Tx, n int) {
	for i := 0; i < n; i++ {
		l.mu.Lock()
		if l.closed || l.w == nil {
			l.mu.Unlock()
			return
		}
		if l.loadHead >= len(l.loadQueue) {
			l.mu.Unlock()
			break
		}
		pos := l.loadQueue[l.loadHead]
		w := tx.World()
		l.pending[pos] = struct{}{}

		// Advance the head instead of reslicing the load queue, so that its full capacity can be reused.
		if l.loadHead++; l.loadHead == len(l.loadQueue) {
			l.loadQueue, l.loadHead = l.loadQueue[:0], 0
		}
		l.mu.Unlock()

		if !w.loadChunkAsync(tx, pos, func(tx2 *Tx, col *Column) {
			l.viewChunk(tx2, pos, col)
		}) {
			l.mu.Lock()
			delete(l.pending, pos)
			l.queueLoad(pos)
			l.mu.Unlock()
		}
	}
}

// viewChunk passes a loaded chunk to the Loader's Viewer. If the chunk failed
// to load, it is queued to be loaded again.
func (l *Loader) viewChunk(tx *Tx, pos ChunkPos, c *Column) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed || l.viewer == nil || l.w == nil || l.w != tx.World() {
		return
	}
	delete(l.pending, pos)
	if c == nil {
		l.queueLoad(pos)
		return
	}
	if _, ok := l.loaded[pos]; ok {
		return
	}
	if !l.withinLoadRadius(pos) {
		return
	}
	l.viewer.ViewChunk(pos, l.w.Dimension(), c.BlockEntities, c.Chunk)
	l.w.addViewer(tx, c, l)

	l.loaded[pos] = c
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
// are currently shown to it.
func (l *Loader) Close(tx *Tx) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for pos := range l.loaded {
		tx.World().removeViewer(tx, pos, l)
	}
	l.loaded = map[ChunkPos]*Column{}
	clear(l.pending)

	l.w.viewerMu.Lock()
	delete(l.w.viewers, l)
	l.w.viewerMu.Unlock()

	l.closed = true
	l.viewer = nil
}

// world sets the loader's world, adds them to the world's viewer list, then starts populating the load queue.
// This is only here to get rid of duplicated code, ChangeWorld should be used instead of this.
func (l *Loader) world(new *World) {
	l.w = new
	l.w.addWorldViewer(l)
	l.populateLoadQueue()
}

// evictUnused gets rid of chunks in the loaded map which are no longer within the chunk radius of the loader,
// and should therefore be removed.
func (l *Loader) evictUnused(tx *Tx) {
	for pos := range l.loaded {
		if !l.withinLoadRadius(pos) {
			delete(l.loaded, pos)
			l.w.removeViewer(tx, pos, l)
		}
	}
}

// withinLoadRadius checks if a chunk position is within the Loader's radius.
func (l *Loader) withinLoadRadius(pos ChunkPos) bool {
	return int(chunkDistance(pos, l.pos)) <= l.r
}

// chunkDistance returns the rounded distance between two chunk positions.
func chunkDistance(a, b ChunkPos) int32 {
	diffX, diffZ := float64(a[0])-float64(b[0]), float64(a[1])-float64(b[1])
	return int32(math.Round(math.Sqrt(diffX*diffX + diffZ*diffZ)))
}

// queueLoad adds pos back to the load queue, unless it is already loaded,
// queued, or no longer within the radius of the Loader.
func (l *Loader) queueLoad(pos ChunkPos) {
	if l.closed || l.w == nil || !l.withinLoadRadius(pos) {
		return
	}
	if _, ok := l.loaded[pos]; ok {
		return
	}
	if _, ok := l.pending[pos]; ok {
		return
	}
	for _, queued := range l.loadQueue[l.loadHead:] {
		if queued == pos {
			return
		}
	}
	if l.loadHead > 0 && len(l.loadQueue) == cap(l.loadQueue) {
		// Reclaim the space in front of the head instead of growing the queue.
		n := copy(l.loadQueue, l.loadQueue[l.loadHead:])
		l.loadQueue, l.loadHead = l.loadQueue[:n], 0
	}
	l.loadQueue = append(l.loadQueue, pos)
}

// populateLoadQueue populates the load queue of the loader. This method is called once to create the order in
// which chunks around the position the loader is now in should be loaded. Chunks are ordered to be loaded
// from the middle outwards.
func (l *Loader) populateLoadQueue() {
	l.loadQueue, l.loadHead = l.loadQueue[:0], 0
	for _, offset := range loadOrder(l.r) {
		pos := ChunkPos{l.pos[0] + offset[0], l.pos[1] + offset[1]}
		if _, ok := l.loaded[pos]; ok {
			// The chunk was already loaded, so we don't need to do anything.
			continue
		}
		if _, ok := l.pending[pos]; ok {
			// The chunk is already queued to be loaded.
			continue
		}
		l.loadQueue = append(l.loadQueue, pos)
	}
}

// maxCachedRadius is the highest chunk radius that the load order is cached for.
const maxCachedRadius = 32

// cachedLoadOrder returns the load order for maxCachedRadius, which must not be modified.
var cachedLoadOrder = sync.OnceValue(func() []ChunkPos {
	return newLoadOrder(maxCachedRadius)
})

// loadOrder returns the offsets of all chunks within radius r of a centre chunk, ordered from the middle
// outwards. The slice returned may be shared and must not be modified.
func loadOrder(r int) []ChunkPos {
	if r < 0 {
		return nil
	}
	if r > maxCachedRadius {
		return newLoadOrder(r)
	}
	// Offsets are ordered by distance first, so the order for a smaller radius is a prefix of the cached one.
	offsets := cachedLoadOrder()
	n, _ := slices.BinarySearchFunc(offsets, int32(r)+1, func(offset ChunkPos, dist int32) int {
		return cmp.Compare(chunkDistance(offset, ChunkPos{}), dist)
	})
	return offsets[:n]
}

// newLoadOrder creates the load order for radius r. Offsets at an equal distance are ordered by x, then z.
func newLoadOrder(r int) []ChunkPos {
	// The order for a larger radius would not fit in memory, but r must not overflow an int32 below.
	r = min(r, math.MaxInt16)
	byDistance := make([][]ChunkPos, r+1)
	for x := -r; x <= r; x++ {
		for z := -r; z <= r; z++ {
			offset := ChunkPos{int32(x), int32(z)}
			if dist := int(chunkDistance(offset, ChunkPos{})); dist <= r {
				byDistance[dist] = append(byDistance[dist], offset)
			}
		}
	}
	return slices.Concat(byDistance...)
}
