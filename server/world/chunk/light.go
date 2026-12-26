package chunk

import "github.com/df-mc/dragonfly/server/block/cube"

// insertBlockLightNodes iterates over the chunk and looks for blocks that have a light level of at least 1.
// If one is found, a node is added for it to the node queue.
func (a *lightArea) insertBlockLightNodes(queue *lightQueue) {
	a.iterSubChunks(a.anyLightBlocks, func(pos cube.Pos) {
		if level := a.highest(pos, a.br.LightBlock); level > 0 {
			a.raise(queue, pos, level, BlockLight)
		}
	})
}

// anyLightBlocks checks if there are any blocks in the SubChunk passed that emit light.
func (a *lightArea) anyLightBlocks(sub *SubChunk) bool {
	for _, layer := range sub.storages {
		for _, id := range layer.palette.values {
			if a.br.LightBlock(id) != 0 {
				return true
			}
		}
	}
	return false
}

// insertSkyLightNodes iterates over the chunk and inserts a light node anywhere at the highest block in the
// chunk. In addition, any skylight above those nodes will be set to 15.
func (a *lightArea) insertSkyLightNodes(queue *lightQueue) {
	a.iterHeightmap(func(x, z int, height, highestNeighbour, highestY int) {
		pos := cube.Pos{x, height, z}
		if height <= a.r.Max() {
			// Only set light if we're not at the top of the world.
			a.setLight(pos, SkyLight, 15)
		}
		for y := pos[1]; y < highestY; y++ {
			// We can do a bit of an optimisation here: We don't need to insert nodes if the neighbours are
			// lower than the current one, on the same Y level, or one level higher, because light in
			// this column can't spread below that anyway.
			if pos[1]++; pos[1] < highestNeighbour {
				a.raise(queue, pos, 15, SkyLight)
				continue
			}
			// Fill the rest with full skylight.
			a.setLight(pos, SkyLight, 15)
		}
	})
}

// insertLightSpreadingNodes inserts light nodes into the node queue passed which, when propagated, will
// spread into the neighbouring chunks.
func (a *lightArea) insertLightSpreadingNodes(queue *lightQueue, lt light) {
	a.iterEdges(lt, func(pa, pb cube.Pos) {
		la, lb := a.light(pa, lt), a.light(pb, lt)
		if la < lb {
			// Light can only spread from the brighter side to the darker side.
			pb, la, lb = pa, lb, la
		}
		if filter := a.highest(pb, a.br.FilteringBlock) + 1; la > filter && la-filter > lb {
			a.raise(queue, pb, la-filter, lt)
		}
	})
}

// raise sets the light at a cube.Pos to a higher level and queues a node to spread it to the neighbours. Setting the
// light right away prevents the same position from being queued by several neighbours.
func (a *lightArea) raise(queue *lightQueue, pos cube.Pos, level uint8, lt light) {
	a.setLight(pos, lt, level)
	if level > 1 {
		// Every neighbour attenuates light by at least one, so a level of one cannot spread any further.
		queue.push(a.node(pos, level, lt))
	}
}

// propagate spreads the next light node in the node queue passed through the lightArea a. propagate adds the neighbours
// of the node to the queue for as long as it is able to spread.
func (a *lightArea) propagate(queue *lightQueue) {
	n, ok := queue.pop()
	if !ok {
		return
	}
	pos, level, lt := a.unpack(n)
	if a.light(pos, lt) > level {
		// The light was raised again after this node was queued, so a node with a higher level was queued too.
		return
	}

	x, y, z := pos[0], pos[1], pos[2]
	a.propagateNeighbour(queue, lt, level, x+1, y, z)
	a.propagateNeighbour(queue, lt, level, x-1, y, z)
	a.propagateNeighbour(queue, lt, level, x, y+1, z)
	a.propagateNeighbour(queue, lt, level, x, y-1, z)
	a.propagateNeighbour(queue, lt, level, x, y, z+1)
	a.propagateNeighbour(queue, lt, level, x, y, z-1)
}

func (a *lightArea) propagateNeighbour(queue *lightQueue, lt light, level uint8, x, y, z int) {
	if y < a.r.Min() || y > a.r.Max() || x < a.baseX || z < a.baseZ || x >= a.baseX+a.w*16 || z >= a.baseZ+a.w*16 {
		return
	}
	pos := cube.Pos{x, y, z}
	current := a.light(pos, lt)
	if current+1 >= level {
		// Light is attenuated by at least one, so skip the more expensive block lookup.
		return
	}
	if filter := a.highest(pos, a.br.FilteringBlock) + 1; level > filter && current < level-filter {
		a.raise(queue, pos, level-filter, lt)
	}
}

// lightNode is a light level to spread from a position. From the lowest bit up, it holds the level (4 bits), a flag set
// for sky light (1 bit) and the X (20 bits), Z (20 bits) and Y (19 bits) offsets in the lightArea.
type lightNode uint64

const (
	lightNodeSky    = 1 << 4
	lightNodeXShift = 5
	lightNodeZShift = 25
	lightNodeYShift = 45
	lightNodeXZMask = 1<<20 - 1
)

// node creates a new lightNode using the position, level and light type passed.
func (a *lightArea) node(pos cube.Pos, level uint8, lt light) lightNode {
	x, y, z := lightNode(pos[0]-a.baseX), lightNode(pos[1]-a.r[0]), lightNode(pos[2]-a.baseZ)
	// Mask the level, so that a BlockRegistry returning one above 15 cannot change the light type.
	n := y<<lightNodeYShift | z<<lightNodeZShift | x<<lightNodeXShift | lightNode(level&0xf)
	if lt == SkyLight {
		n |= lightNodeSky
	}
	return n
}

// unpack returns the position, level and light type that the lightNode was created with.
func (a *lightArea) unpack(n lightNode) (pos cube.Pos, level uint8, lt light) {
	lt = BlockLight
	if n&lightNodeSky != 0 {
		lt = SkyLight
	}
	// Shift before converting to int, which may only be 32 bits wide.
	x, y, z := int(n>>lightNodeXShift&lightNodeXZMask), int(n>>lightNodeYShift), int(n>>lightNodeZShift&lightNodeXZMask)
	return cube.Pos{x + a.baseX, y + a.r[0], z + a.baseZ}, uint8(n & 0xf), lt
}
