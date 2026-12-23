package entity

import (
	"testing"

	"github.com/df-mc/dragonfly/server/world"
)

func TestArrowPiercingLevelNBT(t *testing.T) {
	for level := 0; level <= 4; level++ {
		conf := arrowConf
		conf.PiercingLevel = level
		m := ArrowType.EncodeNBT(&world.EntityData{Data: conf.New()})

		var data world.EntityData
		ArrowType.DecodeNBT(m, &data)
		if got := data.Data.(*ProjectileBehaviour).conf.PiercingLevel; got != level {
			t.Errorf("got Piercing level %d after reloading arrow, want %d", got, level)
		}
	}
}
