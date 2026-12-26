package session

import (
	"reflect"
	"slices"
	"sync"

	"github.com/df-mc/dragonfly/server/internal/iteminternal"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Catalogue caches the recipes and creative inventory sent to joining players, so that they are not encoded for every
// session. A zero Catalogue is ready for use and must not be copied after first use.
type Catalogue struct {
	mu  sync.Mutex
	cur *catalogueData
}

// catalogueData holds everything encoded for one BlockRegistry at one registry revision. It is read by multiple
// sessions concurrently and must not be modified. Packets must be cloned before sending them, because a
// minecraft.Protocol may convert them in place.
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
	if c == nil || !reflect.ValueOf(br).Comparable() {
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

// cloneCreativeContent returns a deep copy of the packet passed.
func cloneCreativeContent(pk *packet.CreativeContent) *packet.CreativeContent {
	groups, items := slices.Clone(pk.Groups), slices.Clone(pk.Items)
	for i := range groups {
		groups[i].Icon.NBTData = cloneNBT(groups[i].Icon.NBTData)
	}
	for i := range items {
		items[i].Item.NBTData = cloneNBT(items[i].Item.NBTData)
	}
	return &packet.CreativeContent{Groups: groups, Items: items}
}

// cloneCraftingData returns a deep copy of a packet created by craftingData.
func cloneCraftingData(pk *packet.CraftingData) *packet.CraftingData {
	c := *pk
	c.ShapedRecipes = slices.Clone(pk.ShapedRecipes)
	for i := range c.ShapedRecipes {
		r := &c.ShapedRecipes[i]
		r.Input, r.Output = cloneIngredients(r.Input), cloneStacks(r.Output)
	}
	c.ShapelessRecipes = slices.Clone(pk.ShapelessRecipes)
	for i := range c.ShapelessRecipes {
		r := &c.ShapelessRecipes[i]
		r.Input, r.Output = cloneIngredients(r.Input), cloneStacks(r.Output)
	}
	c.UserDataShapelessRecipes = slices.Clone(pk.UserDataShapelessRecipes)
	for i := range c.UserDataShapelessRecipes {
		r := &c.UserDataShapelessRecipes[i]
		r.Input, r.Output = cloneIngredients(r.Input), cloneStacks(r.Output)
	}
	c.SmithingTransformRecipes = slices.Clone(pk.SmithingTransformRecipes)
	for i := range c.SmithingTransformRecipes {
		r := &c.SmithingTransformRecipes[i]
		r.Base, r.Addition, r.Template = cloneIngredient(r.Base), cloneIngredient(r.Addition), cloneIngredient(r.Template)
		r.Result.NBTData = cloneNBT(r.Result.NBTData)
	}
	c.SmithingTrimRecipes = slices.Clone(pk.SmithingTrimRecipes)
	for i := range c.SmithingTrimRecipes {
		r := &c.SmithingTrimRecipes[i]
		r.Base, r.Addition, r.Template = cloneIngredient(r.Base), cloneIngredient(r.Addition), cloneIngredient(r.Template)
	}
	c.MultiRecipes = slices.Clone(pk.MultiRecipes)
	c.PotionRecipes = slices.Clone(pk.PotionRecipes)
	c.PotionContainerChangeRecipes = slices.Clone(pk.PotionContainerChangeRecipes)
	return &c
}

// cloneStacks returns a deep copy of the item stacks passed.
func cloneStacks(stacks []protocol.ItemStack) []protocol.ItemStack {
	stacks = slices.Clone(stacks)
	for i := range stacks {
		stacks[i].NBTData = cloneNBT(stacks[i].NBTData)
	}
	return stacks
}

// cloneIngredients returns a deep copy of the recipe ingredients passed.
func cloneIngredients(ingredients []protocol.ItemDescriptorCount) []protocol.ItemDescriptorCount {
	ingredients = slices.Clone(ingredients)
	for i := range ingredients {
		ingredients[i] = cloneIngredient(ingredients[i])
	}
	return ingredients
}

// cloneIngredient returns a deep copy of the recipe ingredient passed.
func cloneIngredient(i protocol.ItemDescriptorCount) protocol.ItemDescriptorCount {
	switch d := i.Descriptor.(type) {
	case *protocol.DefaultItemDescriptor:
		c := *d
		i.Descriptor = &c
	case *protocol.ItemTagItemDescriptor:
		c := *d
		i.Descriptor = &c
	}
	return i
}

// cloneNBT returns a deep copy of the NBT compound passed, or nil if it is empty.
func cloneNBT(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	c := make(map[string]any, len(m))
	for k, v := range m {
		c[k] = cloneNBTValue(v)
	}
	return c
}

// cloneNBTValue returns a deep copy of an NBT compound or list. Any other value is returned as is.
func cloneNBTValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return cloneNBT(v)
	case []map[string]any:
		v = slices.Clone(v)
		for i := range v {
			v[i] = cloneNBT(v[i])
		}
		return v
	case []any:
		v = slices.Clone(v)
		for i := range v {
			v[i] = cloneNBTValue(v[i])
		}
		return v
	}
	return v
}
