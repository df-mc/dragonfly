package world

import (
	"cmp"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/internal/sliceutil"
)

// ticker implements World ticking methods.
type ticker struct {
	interval time.Duration
}

// tickLoop starts ticking the World 20 times every second, updating all
// entities, blocks and other features such as the time and weather of the
// world, as required.
func (t ticker) tickLoop(w *World) {
	tc := time.NewTicker(t.interval)
	defer tc.Stop()
	for {
		select {
		case <-tc.C:
			<-w.exec(t.tick)
		case <-w.closing:
			// World is being closed: Stop ticking and get rid of a task.
			w.running.Done()
			return
		}
	}
}

// AdvanceTick advances the World by a single tick. It is generally only useful
// for Worlds created with Config.Synchronous set: other Worlds tick
// automatically 20 times per second. Synchronous Worlds tick loaded chunks
// even when no viewers are present.
func (w *World) AdvanceTick() {
	<-w.exec(ticker{}.tick)
}

// tick performs a tick on the World and updates the time, weather, blocks and
// entities that require updates.
func (t ticker) tick(tx *Tx) {
	viewers, loaders := tx.World().allViewers()
	w := tx.World()

	w.set.Lock()
	if s := w.set.Spawn; s[1] > tx.Range()[1] && w.Dimension() == Overworld {
		// Vanilla will set the spawn position's Y value to max to indicate that
		// the player should spawn at the highest position in the world.
		w.set.Spawn[1] = tx.highestObstructingBlock(s[0], s[2]) + 1
	}
	if len(viewers) == 0 && w.set.CurrentTick != 0 && !w.conf.Synchronous {
		// Don't continue ticking if no viewers are in the world. Synchronous
		// worlds only tick on explicit AdvanceTick calls, so they always tick.
		w.set.Unlock()
		return
	}
	if w.advance {
		w.set.CurrentTick++
		if w.set.TimeCycle {
			w.set.Time++
		}
		if w.set.WeatherCycle {
			w.advanceWeather()
		}
	}

	rain, thunder, tick, tim, cycle := w.set.Raining, w.set.Thundering && w.set.Raining, w.set.CurrentTick, int(w.set.Time), w.set.TimeCycle

	tryAdvanceDay := false
	if tx.w.set.RequiredSleepTicks > 0 {
		tx.w.set.RequiredSleepTicks--
		tryAdvanceDay = tx.w.set.RequiredSleepTicks <= 0
	}

	w.set.Unlock()

	if tryAdvanceDay {
		t.tryAdvanceDay(tx, cycle)
	}

	if tick%20 == 0 {
		for _, viewer := range viewers {
			if w.Dimension().TimeCycle() && cycle {
				viewer.ViewTime(tim)
			}
			if w.Dimension().WeatherCycle() {
				viewer.ViewWeather(rain, thunder)
			}
		}
	}
	if thunder {
		w.tickLightning(tx)
	}

	t.tickEntities(tx, tick)
	w.scheduledUpdates.tick(tx, tick)
	t.tickBlocksRandomly(tx, loaders, tick)
	t.performNeighbourUpdates(tx)
	w.redstone.tick(tx, tick)
}

// performNeighbourUpdates performs all block updates that came as a result of a neighbouring block being changed.
func (t ticker) performNeighbourUpdates(tx *Tx) {
	updates := slices.Clone(tx.World().neighbourUpdates)
	clear(tx.World().neighbourUpdates)
	tx.World().neighbourUpdates = tx.World().neighbourUpdates[:0]

	for _, update := range updates {
		pos, changedNeighbour := update.pos, update.neighbour
		if ticker, ok := tx.Block(pos).(NeighbourUpdateTicker); ok {
			ticker.NeighbourUpdateTick(pos, changedNeighbour, tx)
		}
		if liquid, ok := tx.additionalLiquid(pos); ok {
			if ticker, ok := liquid.(NeighbourUpdateTicker); ok {
				ticker.NeighbourUpdateTick(pos, changedNeighbour, tx)
			}
		}
	}
}

// tickBlocksRandomly executes random block ticks in loaded chunks within range of loaders.
func (t ticker) tickBlocksRandomly(tx *Tx, loaders []*Loader, tick int64) {
	var (
		r             = int32(tx.World().tickRange())
		g             randUint4
		blockEntities []cube.Pos
		randomBlocks  []cube.Pos
	)
	if r == 0 {
		// NOP if the simulation distance is 0.
		return
	}

	loaded := make([]ChunkPos, 0, len(loaders))
	if tx.World().conf.Synchronous {
		loaded = slices.Collect(maps.Keys(tx.World().chunks))
	} else {
		for _, loader := range loaders {
			loader.mu.RLock()
			pos := loader.pos
			loader.mu.RUnlock()

			loaded = append(loaded, pos)
		}
	}

	for pos, c := range tx.World().chunks {
		if !t.anyWithinDistance(pos, loaded, r) {
			// No loaders in this chunk that are within the simulation distance, so proceed to the next.
			continue
		}
		blockEntities = append(blockEntities, slices.Collect(maps.Keys(c.BlockEntities))...)

		cx, cz := int(pos[0]<<4), int(pos[1]<<4)

		// We generate up to j random positions for every sub chunk.
		for j := 0; j < tx.World().conf.RandomTickSpeed; j++ {
			x, y, z := g.uint4(tx.World().r), g.uint4(tx.World().r), g.uint4(tx.World().r)

			for i, sub := range c.Sub() {
				if sub.Empty() {
					// SubChunk is empty, so skip it right away.
					continue
				}
				// Generally we would want to make sure the block has its block entities, but provided blocks
				// with block entities are generally ticked already, we are safe to assume that blocks
				// implementing the RandomTicker don't rely on additional block entity data.
				if rid := sub.Layers()[0].At(x, y, z); tx.World().conf.Blocks.RandomTickBlock(rid) {
					subY := (i + (tx.Range().Min() >> 4)) << 4
					randomBlocks = append(randomBlocks, cube.Pos{cx + int(x), subY + int(y), cz + int(z)})

					// Only generate new coordinates if a tickable block was actually found. If not, we can just re-use
					// the coordinates for the next sub chunk.
					x, y, z = g.uint4(tx.World().r), g.uint4(tx.World().r), g.uint4(tx.World().r)
				}
			}
		}
	}

	for _, pos := range randomBlocks {
		if rb, ok := tx.Block(pos).(RandomTicker); ok {
			rb.RandomTick(pos, tx, tx.World().r)
		}
	}
	for _, pos := range blockEntities {
		if tb, ok := tx.Block(pos).(TickerBlock); ok {
			tb.Tick(tick, pos, tx)
		}
	}
}

// anyWithinDistance checks if any of the ChunkPos loaded are within the distance r of the ChunkPos pos.
func (t ticker) anyWithinDistance(pos ChunkPos, loaded []ChunkPos, r int32) bool {
	for _, chunkPos := range loaded {
		xDiff, zDiff := chunkPos[0]-pos[0], chunkPos[1]-pos[1]
		if (xDiff*xDiff)+(zDiff*zDiff) <= r*r {
			// The chunk was within the simulation distance of at least one viewer, so we can proceed to
			// ticking the block.
			return true
		}
	}
	return false
}

// tickEntities ticks all entities in the world, making sure they are still located in the correct chunks and
// updating where necessary.
func (t ticker) tickEntities(tx *Tx, tick int64) {
	for handle, lastPos := range tx.World().entities {
		e := handle.mustEntity(tx)
		chunkPos := chunkPosFromVec3(handle.data.Pos)

		c, ok := tx.World().chunks[chunkPos]
		if !ok {
			continue
		}

		if lastPos != chunkPos {
			// The entity was stored using an outdated chunk position. We update it and make sure it is ready
			// for loaders to view it.
			tx.World().entities[handle] = chunkPos
			c.Entities = append(c.Entities, handle)

			var viewers []Viewer

			// When changing an entity's world, then teleporting it immediately, we could end up in a situation
			// where the old chunk of the entity was not loaded. In this case, it should be safe simply to ignore
			// the loaders from the old chunk. We can assume they never saw the entity in the first place.
			if old, ok := tx.World().chunks[lastPos]; ok {
				old.Entities = sliceutil.DeleteVal(old.Entities, handle)
				viewers = old.viewers
			}

			for _, viewer := range viewers {
				if slices.Index(c.viewers, viewer) == -1 {
					// First we hide the entity from all loaders that were previously viewing it, but no
					// longer are.
					viewer.HideEntity(e)
				}
			}
			for _, viewer := range c.viewers {
				if slices.Index(viewers, viewer) == -1 {
					// Then we show the entity to all loaders that are now viewing the entity in the new
					// chunk.
					showEntity(e, viewer)
				}
			}
		}

		if tx.World().conf.Synchronous || len(c.viewers) > 0 {
			if te, ok := e.(TickerEntity); ok {
				te.Tick(tx, tick)
			}
		}
	}
}

// randUint4 is a structure used to generate random uint4s.
type randUint4 struct {
	x uint64
	n uint8
}

// uint4 returns a random uint4.
func (g *randUint4) uint4(r *rand.Rand) uint8 {
	if g.n == 0 {
		g.x = r.Uint64()
		g.n = 16
	}
	val := g.x & 0b1111

	g.x >>= 4
	g.n--
	return uint8(val)
}

// scheduledTickQueue implements a queue for scheduled block updates. Scheduled
// block updates are both position and block type specific.
type scheduledTickQueue struct {
	ticks         scheduledTickHeap
	due           []scheduledTick              // Ticks currently being processed by tick.
	detached      map[ChunkPos][]scheduledTick // Ticks held outside of the heap by detachChunks.
	furthestTicks map[scheduledTickIndex]int64
	currentTick   int64
	nextOrder     uint64
}

type scheduledTick struct {
	pos   cube.Pos
	b     Block
	bhash uint64
	t     int64
	order uint64 // Position in the order in which ticks were scheduled.
}

// scheduledTickHeap is a binary min-heap with the earliest scheduled tick at
// index 0. Unlike container/heap, it does not allocate for every push and pop.
type scheduledTickHeap []scheduledTick

// push adds a scheduled tick to the heap.
func (h *scheduledTickHeap) push(t scheduledTick) {
	*h = append(*h, t)
	s := *h
	for i := len(s) - 1; i > 0; {
		parent := (i - 1) / 2
		if s[parent].t <= s[i].t {
			return
		}
		s[parent], s[i] = s[i], s[parent]
		i = parent
	}
}

// pop removes the earliest scheduled tick from the heap and returns it.
func (h *scheduledTickHeap) pop() scheduledTick {
	s, last := *h, len(*h)-1
	t := s[0]
	s[0], s[last] = s[last], scheduledTick{}
	*h = s[:last]
	h.down(0)
	return t
}

// init restores the heap order after arbitrary changes.
func (h scheduledTickHeap) init() {
	for i := len(h)/2 - 1; i >= 0; i-- {
		h.down(i)
	}
}

// down moves the scheduled tick at index i down to its place in the heap.
func (h scheduledTickHeap) down(i int) {
	for {
		child := 2*i + 1
		if child >= len(h) {
			return
		}
		if right := child + 1; right < len(h) && h[right].t < h[child].t {
			child = right
		}
		if h[i].t <= h[child].t {
			return
		}
		h[i], h[child] = h[child], h[i]
		i = child
	}
}

type scheduledTickIndex struct {
	pos  cube.Pos
	hash uint64
}

// newScheduledTickQueue creates a queue for scheduled block ticks.
func newScheduledTickQueue(tick int64) *scheduledTickQueue {
	return &scheduledTickQueue{furthestTicks: make(map[scheduledTickIndex]int64), currentTick: tick}
}

// tick processes scheduled ticks, calling ScheduledTicker.ScheduledTick for any
// block update that is scheduled for the tick passed, and removing it from the
// queue. Updates due are processed in the order in which they were scheduled.
func (queue *scheduledTickQueue) tick(tx *Tx, tick int64) {
	queue.currentTick = tick

	for len(queue.ticks) > 0 && queue.ticks[0].t <= tick {
		queue.due = append(queue.due, queue.ticks.pop())
	}
	sortScheduledTicks(queue.due)

	w := tx.World()
	for _, t := range queue.due {
		b := tx.Block(t.pos)
		if ticker, ok := b.(ScheduledTicker); ok && w.conf.Blocks.BlockHash(b) == t.bhash {
			ticker.ScheduledTick(t.pos, tx, w.r)
		} else if liquid, ok := tx.additionalLiquid(t.pos); ok && w.conf.Blocks.BlockHash(liquid) == t.bhash {
			if ticker, ok := liquid.(ScheduledTicker); ok {
				ticker.ScheduledTick(t.pos, tx, w.r)
			}
		}
	}

	// Clear scheduled ticks that were processed from the queue.
	for _, t := range queue.due {
		index := scheduledTickIndex{pos: t.pos, hash: t.bhash}
		if queue.furthestTicks[index] <= tick {
			delete(queue.furthestTicks, index)
		}
	}
	clear(queue.due)
	queue.due = queue.due[:0]
}

// schedule schedules a block update at the position passed for the block type
// passed after a specific delay. A block update is only scheduled if no block
// update with the same position and block type is already scheduled at a later
// time than the newly scheduled update.
func (queue *scheduledTickQueue) schedule(br BlockRegistry, pos cube.Pos, b Block, delay time.Duration) {
	resTick := queue.currentTick + int64(max(delay/(time.Second/20), 1))
	index := scheduledTickIndex{pos: pos, hash: br.BlockHash(b)}
	if t, ok := queue.furthestTicks[index]; ok && t >= resTick && t > queue.currentTick {
		return
	}
	queue.furthestTicks[index] = resTick
	queue.push(scheduledTick{pos: pos, t: resTick, b: b, bhash: index.hash})
}

// push adds a scheduled tick to the queue, ordered after all ticks added
// before it.
func (queue *scheduledTickQueue) push(t scheduledTick) {
	t.order = queue.nextOrder
	queue.nextOrder++

	pos := chunkPosFromBlockPos(t.pos)
	if ticks, ok := queue.detached[pos]; ok {
		queue.detached[pos] = append(ticks, t)
		return
	}
	queue.ticks.push(t)
}

// retarget moves the ticks scheduled at pos for from over to to, for a block whose state changed
// without a block update, so that they still run.
func (queue *scheduledTickQueue) retarget(br BlockRegistry, pos cube.Pos, from, to Block) {
	old := scheduledTickIndex{pos: pos, hash: br.BlockHash(from)}
	furthest, ok := queue.furthestTicks[old]
	if !ok {
		return
	}
	index := scheduledTickIndex{pos: pos, hash: br.BlockHash(to)}
	// Loading a chunk while processing ticks may retarget those still due.
	for _, ticks := range [][]scheduledTick{queue.ticks, queue.due, queue.detached[chunkPosFromBlockPos(pos)]} {
		for i, t := range ticks {
			if t.pos == pos && t.bhash == old.hash {
				ticks[i].b, ticks[i].bhash = to, index.hash
			}
		}
	}
	delete(queue.furthestTicks, old)
	queue.furthestTicks[index] = max(queue.furthestTicks[index], furthest)
}

// fromChunk returns all scheduled ticks positioned within a ChunkPos, in the
// order in which they were scheduled.
func (queue *scheduledTickQueue) fromChunk(pos ChunkPos) []scheduledTick {
	if ticks, ok := queue.detached[pos]; ok {
		return ticks
	}
	var m []scheduledTick
	for _, t := range queue.ticks {
		if pos == chunkPosFromBlockPos(t.pos) {
			m = append(m, t)
		}
	}
	sortScheduledTicks(m)
	return m
}

// fromChunks returns the result of fromChunk for every ChunkPos passed, while
// searching the queue only once.
func (queue *scheduledTickQueue) fromChunks(positions []ChunkPos) map[ChunkPos][]scheduledTick {
	if len(queue.ticks) == 0 || len(positions) == 0 {
		return nil
	}
	if len(positions) == 1 {
		return map[ChunkPos][]scheduledTick{positions[0]: queue.fromChunk(positions[0])}
	}
	m := make(map[ChunkPos][]scheduledTick, len(positions))
	for _, pos := range positions {
		m[pos] = nil
	}
	for _, t := range queue.ticks {
		pos := chunkPosFromBlockPos(t.pos)
		if ticks, ok := m[pos]; ok {
			m[pos] = append(ticks, t)
		}
	}
	for _, ticks := range m {
		sortScheduledTicks(ticks)
	}
	return m
}

// sortScheduledTicks sorts ticks by the order in which they were scheduled.
func sortScheduledTicks(ticks []scheduledTick) {
	slices.SortFunc(ticks, func(a, b scheduledTick) int {
		return cmp.Compare(a.order, b.order)
	})
}

// removeChunk removes all scheduled ticks positioned within a ChunkPos.
func (queue *scheduledTickQueue) removeChunk(pos ChunkPos) {
	if ticks, ok := queue.detached[pos]; ok {
		for _, t := range ticks {
			delete(queue.furthestTicks, scheduledTickIndex{pos: t.pos, hash: t.bhash})
		}
		delete(queue.detached, pos)
		return
	}
	queue.deleteFunc(func(t scheduledTick) bool {
		if chunkPosFromBlockPos(t.pos) != pos {
			return false
		}
		delete(queue.furthestTicks, scheduledTickIndex{pos: t.pos, hash: t.bhash})
		return true
	})
}

// deleteFunc deletes all scheduled ticks from the heap for which f returns
// true.
func (queue *scheduledTickQueue) deleteFunc(f func(t scheduledTick) bool) {
	n := len(queue.ticks)
	if queue.ticks = slices.DeleteFunc(queue.ticks, f); len(queue.ticks) != n {
		queue.ticks.init()
	}
}

// detachChunks moves the scheduled ticks of the chunks passed out of the heap,
// so that removing these chunks one by one does not search it every time. The
// ticks otherwise remain part of the queue. attachChunks must be called before
// the queue is next ticked.
func (queue *scheduledTickQueue) detachChunks(positions []ChunkPos) {
	if len(positions) < 2 {
		return
	}
	queue.detached = queue.fromChunks(positions)
	queue.deleteFunc(func(t scheduledTick) bool {
		_, ok := queue.detached[chunkPosFromBlockPos(t.pos)]
		return ok
	})
}

// attachChunks moves scheduled ticks of detached chunks that were not removed
// back to the heap.
func (queue *scheduledTickQueue) attachChunks() {
	for _, ticks := range queue.detached {
		for _, t := range ticks {
			queue.ticks.push(t)
		}
	}
	queue.detached = nil
}

// add adds a slice of scheduled ticks to the queue. It assumes no duplicate
// ticks are present in the slice.
func (queue *scheduledTickQueue) add(ticks []scheduledTick) {
	for _, t := range ticks {
		queue.push(t)
		index := scheduledTickIndex{pos: t.pos, hash: t.bhash}
		if existing, ok := queue.furthestTicks[index]; ok {
			queue.furthestTicks[index] = max(existing, t.t)
		} else {
			queue.furthestTicks[index] = t.t
		}
	}
}
