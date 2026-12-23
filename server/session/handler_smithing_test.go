package session

import (
	"reflect"
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/enchantment"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestSmithingUpgradeTrim(t *testing.T) {
	trim := item.ArmourTrim{Template: item.TemplateSentry(), Material: item.GoldIngot{}}
	preset := item.ArmourTrim{Template: item.TemplateCoast(), Material: item.CopperIngot{}}
	diamond, netherite := item.ArmourTierDiamond{}, item.ArmourTierNetherite{}
	cases := []struct {
		name                string
		input, output, want world.Item
	}{
		{"helmet", item.Helmet{Tier: diamond, Trim: trim}, item.Helmet{Tier: netherite}, item.Helmet{Tier: netherite, Trim: trim}},
		{"chestplate", item.Chestplate{Tier: diamond, Trim: trim}, item.Chestplate{Tier: netherite}, item.Chestplate{Tier: netherite, Trim: trim}},
		{"leggings", item.Leggings{Tier: diamond, Trim: trim}, item.Leggings{Tier: netherite}, item.Leggings{Tier: netherite, Trim: trim}},
		{"boots", item.Boots{Tier: diamond, Trim: trim}, item.Boots{Tier: netherite}, item.Boots{Tier: netherite, Trim: trim}},
		{"untrimmed", item.Helmet{Tier: diamond}, item.Helmet{Tier: netherite}, item.Helmet{Tier: netherite}},
		{"preset", item.Helmet{Tier: diamond, Trim: trim}, item.Helmet{Tier: netherite, Trim: preset}, item.Helmet{Tier: netherite, Trim: preset}},
		{"different piece", item.Helmet{Tier: diamond, Trim: trim}, item.Boots{Tier: netherite}, item.Boots{Tier: netherite}},
		{"different input tier", item.Helmet{Tier: item.ArmourTierIron{}, Trim: trim}, item.Helmet{Tier: netherite}, item.Helmet{Tier: netherite}},
		{"different output tier", item.Helmet{Tier: diamond, Trim: trim}, item.Helmet{Tier: item.ArmourTierIron{}}, item.Helmet{Tier: item.ArmourTierIron{}}},
		{"sword", item.Sword{Tier: item.ToolTierDiamond}, item.Sword{Tier: item.ToolTierNetherite}, item.Sword{Tier: item.ToolTierNetherite}},
	}
	w := world.Config{Synchronous: true}.New()
	defer w.Close()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if err := w.Do(func(tx *world.Tx) {
				pos := cube.Pos{0, 64, 0}
				tx.SetBlock(pos, block.SmithingTable{}, nil)
				input := item.NewStack(tt.input, 1).WithCustomName("armour").WithLore("lore").WithAnvilCost(2).WithValue("key", "value").WithEnchantments(item.NewEnchantment(enchantment.Unbreaking, 1))
				input = input.WithDurability(input.MaxDurability() - 7)
				material := item.NewStack(item.NetheriteIngot{}, 3)
				template := item.NewStack(item.SmithingTemplate{Template: item.TemplateNetheriteUpgrade()}, 2)
				craft := recipe.NewSmithingTransform(item.NewStack(tt.input, 1).WithValue("variants", true), material, template, item.NewStack(tt.output, 1), "smithing_table")
				s := &Session{ui: inventory.New(54, nil), recipes: map[uint32]recipe.Recipe{1: craft}}
				s.containerOpened.Store(true)
				s.openedPos.Store(&pos)
				_ = s.ui.SetItem(smithingInputSlot, input)
				_ = s.ui.SetItem(smithingMaterialSlot, material)
				_ = s.ui.SetItem(smithingTemplateSlot, template)
				h := &ItemStackRequestHandler{changes: map[byte]map[byte]changeInfo{}, responseChanges: map[int32]map[*inventory.Inventory]map[byte]responseChange{}}
				if err := h.handleSmithing(&protocol.CraftRecipeStackRequestAction{RecipeNetworkID: 1}, s, tx); err != nil {
					t.Error(err)
					return
				}
				got, _ := s.ui.Item(craftingResult)
				want := input.WithItem(tt.want)
				if !reflect.DeepEqual(got.Item(), tt.want) {
					t.Errorf("result item = %#v, want %#v", got.Item(), tt.want)
				}
				if !got.Equal(want) {
					t.Errorf("result stack = %v, want %v", got, want)
				}
				for slot, count := range map[int]int{smithingInputSlot: 0, smithingMaterialSlot: 2, smithingTemplateSlot: 1} {
					left, _ := s.ui.Item(slot)
					if left.Count() != count {
						t.Errorf("slot %d count = %d, want %d", slot, left.Count(), count)
					}
				}
			}).Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
