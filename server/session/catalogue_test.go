package session

import (
	"bytes"
	"fmt"
	"net"
	"reflect"
	"sync"
	"testing"
	_ "unsafe" // Imported for compiler directives.

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/internal/nbtconv"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/creative"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/biome"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestCatalogueShared checks that sessions sharing a Catalogue receive the same content as those without one, even if
// other connections convert their packets in place.
func TestCatalogueShared(t *testing.T) {
	world.DefaultBlockRegistry.Finalize()
	registerVanilla()

	conf, want := Config{Catalogue: new(Catalogue)}, join(Config{})
	// Biomes are cached without a Catalogue too, so modifying them could also change want.
	biomes := fmt.Sprint(want.biomes)
	first := join(conf)
	corrupt(reflect.ValueOf(first.packets()))
	if second := join(conf); !reflect.DeepEqual(second, want) || fmt.Sprint(second.biomes) != biomes {
		t.Fatal("content changed after modifying the packets of another session")
	} else if reflect.ValueOf(first.recipes).Pointer() != reflect.ValueOf(second.recipes).Pointer() {
		t.Fatal("expected sessions to share the recipes of their catalogue")
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			c := join(conf)
			if !reflect.DeepEqual(c, want) {
				t.Error("content changed while other sessions joined")
			}
			corrupt(reflect.ValueOf(c.packets()))
		})
	}
	wg.Wait()
}

// TestCloneNBT checks that a cloned NBT compound is equal to the original without sharing any of its values.
func TestCloneNBT(t *testing.T) {
	compound := func() map[string]any {
		return map[string]any{
			"empty":     map[string]any{},
			"compound":  map[string]any{"value": int32(1)},
			"compounds": []map[string]any{{"value": int32(1)}},
			"list":      []any{map[string]any{"value": int32(1)}},
			"bytes":     []byte{1},
			"strings":   []string{"value"},
			"ints":      []int32{1},
			"longs":     []int64{1},
			"floats":    []float32{1},
		}
	}
	original := compound()
	clone := nbtconv.Clone(original)
	if !reflect.DeepEqual(clone, original) {
		t.Fatalf("clone differs from original: %v, want %v", clone, original)
	}
	if corrupt(reflect.ValueOf(clone)); !reflect.DeepEqual(original, compound()) {
		t.Fatalf("original changed after modifying clone: %v", original)
	}
}

// TestCatalogueRegistration checks that content registered after a join is sent on the next join, without changing the
// recipes of sessions that already joined.
func TestCatalogueRegistration(t *testing.T) {
	registerContent()
	conf := Config{Catalogue: new(Catalogue)}
	for name, register := range map[string]func(){
		"group": registerGroup, "item": registerItem, "recipe": registerRecipe, "biome": registerBiome,
	} {
		before := join(conf)
		recipes := len(before.recipes)
		register()
		if after := join(conf); !reflect.DeepEqual(after.counts(), join(Config{}).counts()) || reflect.DeepEqual(after.counts(), before.counts()) {
			t.Errorf("%v: expected registered content to be sent, got %v before and %v after", name, before.counts(), after.counts())
		}
		if len(before.recipes) != recipes {
			t.Errorf("%v: recipes of existing session changed", name)
		}
	}
}

// TestCatalogueConcurrentRegistration checks that content registered while sessions are joining is never missed.
func TestCatalogueConcurrentRegistration(t *testing.T) {
	conf := Config{Catalogue: new(Catalogue)}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			registerContent()
		}
	})
	for range 4 {
		wg.Go(func() {
			for range 5 {
				join(conf)
			}
		})
	}
	wg.Wait()
	if got, want := join(conf).counts(), join(Config{}).counts(); got != want {
		t.Fatalf("expected all registered content to be sent, got %v, want %v", got, want)
	}
}

// uncomparableRegistry is a BlockRegistry that panics when compared.
type uncomparableRegistry struct {
	world.BlockRegistry
	_ []int
}

// TestCatalogueBlockRegistry checks that block runtime IDs are never shared between different block registries.
func TestCatalogueBlockRegistry(t *testing.T) {
	world.DefaultBlockRegistry.Finalize()
	registerContent()
	custom := world.NewBlockRegistry()
	custom.RegisterBlockState(world.BlockState{Name: "test:custom"})
	custom.Finalize()
	if custom.BlockRuntimeID(block.Dirt{}) == world.DefaultBlockRegistry.BlockRuntimeID(block.Dirt{}) {
		t.Fatal("expected custom block to change the runtime ID of dirt")
	}

	var a, b Catalogue
	for i, conf := range []Config{
		{Catalogue: &a, BlockRegistry: world.DefaultBlockRegistry},
		{Catalogue: &b, BlockRegistry: custom},
		{Catalogue: &a, BlockRegistry: custom},
		{Catalogue: &a, BlockRegistry: world.DefaultBlockRegistry},
		{Catalogue: &a, BlockRegistry: uncomparableRegistry{BlockRegistry: custom}},
		{Catalogue: &a, BlockRegistry: uncomparableRegistry{BlockRegistry: custom}},
	} {
		content, want := join(conf), int32(conf.BlockRegistry.BlockRuntimeID(block.Dirt{}))
		items, recipes := content.creative.Items, content.crafting.ShapelessRecipes
		if got := items[len(items)-1].Item.BlockRuntimeID; got != want {
			t.Errorf("join %v: creative item has block runtime ID %v, want %v", i, got, want)
		}
		if got := recipes[len(recipes)-1].Output[0].BlockRuntimeID; got != want {
			t.Errorf("join %v: recipe output has block runtime ID %v, want %v", i, got, want)
		}
	}
}

// registerVanilla registers all vanilla creative items and recipes.
var registerVanilla = sync.OnceFunc(func() {
	registerCreativeItems()
	registerVanillaRecipes()
})

//go:linkname registerCreativeItems github.com/df-mc/dragonfly/server/item/creative.registerCreativeItems
func registerCreativeItems()

//go:linkname registerVanillaRecipes github.com/df-mc/dragonfly/server/item/recipe.registerVanilla
func registerVanillaRecipes()

// registerContent registers at least one creative item, recipe and biome.
func registerContent() {
	registerGroup()
	registerItem()
	registerRecipe()
	registerBiome()
}

func registerGroup() {
	creative.RegisterGroup(creative.Group{Category: creative.NatureCategory(), Name: "test"})
}

func registerItem() {
	creative.RegisterItem(creative.Item{Stack: item.NewStack(block.Dirt{}, 1), Group: "test"})
}

func registerRecipe() {
	recipe.Register(recipe.NewShapeless([]recipe.Item{item.NewStack(item.Stick{}, 1)}, item.NewStack(block.Dirt{}, 1), "crafting_table"))
}

func registerBiome() {
	world.RegisterBiome(testBiome{id: 1000 + len(world.Biomes())})
}

type testBiome struct {
	biome.Plains
	id int
}

func (b testBiome) EncodeBiome() int { return b.id }
func (b testBiome) String() string   { return fmt.Sprint("test", b.id) }

// content holds the registered content received by a joining player.
type content struct {
	recipes  map[uint32]recipe.Recipe
	biomes   *packet.BiomeDefinitionList
	creative *packet.CreativeContent
	crafting *packet.CraftingData
}

// packets returns the packets that hold the content.
func (c content) packets() []packet.Packet {
	return []packet.Packet{c.biomes, c.creative, c.crafting}
}

func (c content) counts() [4]int {
	return [4]int{len(c.recipes), len(c.biomes.BiomeDefinitions), len(c.creative.Groups), len(c.creative.Items)}
}

// join creates a Session using conf and returns the content sent to it.
func join(conf Config) (c content) {
	world.DefaultBlockRegistry.Finalize()
	conn := joinConn{packets: make(chan packet.Packet, 16)}
	s := conf.New(conn)
	defer s.CloseConnection()

	c.recipes = s.recipes
	for c.biomes == nil || c.creative == nil || c.crafting == nil {
		switch pk := (<-conn.packets).(type) {
		case *packet.BiomeDefinitionList:
			c.biomes = pk
		case *packet.CreativeContent:
			c.creative = pk
		case *packet.CraftingData:
			c.crafting = pk
		}
	}
	// Recipe IDs are random.
	for i := range c.crafting.ShapedRecipes {
		c.crafting.ShapedRecipes[i].RecipeID = ""
	}
	for i := range c.crafting.ShapelessRecipes {
		c.crafting.ShapelessRecipes[i].RecipeID = ""
	}
	for i := range c.crafting.UserDataShapelessRecipes {
		c.crafting.UserDataShapelessRecipes[i].RecipeID = ""
	}
	for i := range c.crafting.SmithingTransformRecipes {
		c.crafting.SmithingTransformRecipes[i].RecipeID = ""
	}
	for i := range c.crafting.SmithingTrimRecipes {
		c.crafting.SmithingTrimRecipes[i].RecipeID = ""
	}
	return c
}

// corrupt overwrites everything reachable through v, as a minecraft.Protocol converting a packet in place might.
func corrupt(v reflect.Value) {
	if tags, ok := v.Interface().(protocol.Optional[[]uint16]); ok {
		s, _ := tags.Value()
		clear(s)
		return
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			corrupt(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				corrupt(v.Field(i))
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			corrupt(v.Index(i))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			corrupt(v.MapIndex(k))
		}
		v.Clear()
	}
	if v.CanSet() {
		v.SetZero()
	}
}

// joinConn is a Conn that encodes packets before passing them on.
type joinConn struct {
	Conn
	packets chan packet.Packet
}

func (joinConn) ChunkRadius() int                 { return 0 }
func (joinConn) IdentityData() login.IdentityData { return login.IdentityData{} }
func (joinConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (joinConn) Close() error                     { return nil }

func (c joinConn) WritePacket(pk packet.Packet) error {
	pk.Marshal(protocol.NewWriter(new(bytes.Buffer), 0))
	c.packets <- pk
	return nil
}
