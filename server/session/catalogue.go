package session

import (
	"sync"

	"github.com/df-mc/dragonfly/server/internal/iteminternal"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Catalogue caches the recipes and creative inventory sent to joining players, so that sessions can share them.
// A zero Catalogue is ready for use and must not be copied after first use.
type Catalogue struct {
	mu  sync.Mutex
	cur *catalogueData
}

// catalogueData holds everything encoded for one BlockRegistry at one registry revision. It is read by multiple
// sessions concurrently and must not be modified.
type catalogueData struct {
	br       world.BlockRegistry
	revision uint64

	recipes  map[uint32]recipe.Recipe
	crafting *packet.CraftingData
	creative *packet.CreativeContent
}

// load returns the data for the BlockRegistry passed. Only the last data is kept: It is encoded again if br differs or
// if a recipe or creative item was registered since. A nil Catalogue does not cache anything.
func (c *Catalogue) load(br world.BlockRegistry) *catalogueData {
	if c == nil {
		return newCatalogueData(br)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil || c.cur.br != br || c.cur.revision != iteminternal.CatalogueRevision.Load() {
		c.cur = newCatalogueData(br)
	}
	return c.cur
}

// newCatalogueData encodes all registered recipes and creative items using the BlockRegistry passed.
func newCatalogueData(br world.BlockRegistry) *catalogueData {
	// The revision must be read first: Anything registered while encoding then leads to a new revision.
	data := &catalogueData{br: br, revision: iteminternal.CatalogueRevision.Load()}
	data.crafting, data.recipes = craftingData(br)
	data.creative = creativeContent(br)
	return data
}
