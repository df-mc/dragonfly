package recipe

import (
	"testing"

	"github.com/df-mc/dragonfly/server/item"
)

func TestContainerChangeReagents(t *testing.T) {
	for _, reagent := range []struct {
		name                      string
		input, output, ingredient item.Stack
	}{
		{"splash", item.NewStack(item.Potion{}, 1), item.NewStack(item.SplashPotion{}, 1), item.NewStack(item.Gunpowder{}, 1)},
		{"lingering", item.NewStack(item.SplashPotion{}, 1), item.NewStack(item.LingeringPotion{}, 1), item.NewStack(item.DragonBreath{}, 1)},
	} {
		t.Run(reagent.name, func(t *testing.T) {
			Register(NewPotionContainerChange(reagent.input.Item(), reagent.output.Item(), reagent.ingredient))
			if !ValidBrewingReagent(reagent.ingredient.Item()) {
				t.Fatal("registered container change ingredient is rejected as a brewing reagent")
			}
		})
	}
	if ValidBrewingReagent(item.Stick{}) {
		t.Fatal("stick accepted as a brewing reagent")
	}
}
