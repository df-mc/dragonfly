package session

import (
	"bytes"
	"fmt"
	"net"
	"reflect"
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/creative"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/biome"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestCatalogueShared checks that sessions share packets equal to those sent without a Catalogue.
func TestCatalogueShared(t *testing.T) {
	registerContent()
	conf := Config{Catalogue: new(Catalogue)}
	first, second, uncached := join(conf), join(conf), join(Config{})
	if first.crafting != second.crafting || first.creative != second.creative {
		t.Fatal("expected sessions to share the packets of their catalogue")
	}
	for i := range uncached.crafting.ShapelessRecipes {
		// Recipe IDs are random.
		uncached.crafting.ShapelessRecipes[i].RecipeID = second.crafting.ShapelessRecipes[i].RecipeID
	}
	if !reflect.DeepEqual(second, uncached) {
		t.Fatalf("shared content differs from uncached content:\n%+v\n%+v", second, uncached)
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

// TestCatalogueBlockRegistry checks that block runtime IDs are never shared between different block registries.
func TestCatalogueBlockRegistry(t *testing.T) {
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
	} {
		content, want := join(conf), int32(conf.BlockRegistry.BlockRuntimeID(block.Dirt{}))
		if got := content.creative.Items[0].Item.BlockRuntimeID; got != want {
			t.Errorf("join %v: creative item has block runtime ID %v, want %v", i, got, want)
		}
		if got := content.crafting.ShapelessRecipes[0].Output[0].BlockRuntimeID; got != want {
			t.Errorf("join %v: recipe output has block runtime ID %v, want %v", i, got, want)
		}
	}
}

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
	return c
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
