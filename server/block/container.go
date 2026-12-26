package block

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/world"
)

// ContainerViewer represents a viewer that is able to view a container and its inventory.
type ContainerViewer interface {
	world.Viewer
	// ViewSlotChange views a change of a single slot in the inventory, in which the item was changed to the
	// new item passed.
	ViewSlotChange(slot int, newItem item.Stack)
}

// ContainerOpener represents an entity that is able to open a container.
type ContainerOpener interface {
	// OpenBlockContainer opens a block container at the position passed.
	OpenBlockContainer(pos cube.Pos, tx *world.Tx)
}

// Container represents a container of items, typically a block such as a chest. Containers may have their
// inventory opened by viewers.
type Container interface {
	AddViewer(v ContainerViewer, tx *world.Tx, pos cube.Pos)
	RemoveViewer(v ContainerViewer, tx *world.Tx, pos cube.Pos)
	Inventory(tx *world.Tx, pos cube.Pos) *inventory.Inventory
	ContainerSize() int
}

// slotChange is a change to a slot of a container's inventory, collected while the container is locked so that it may
// be applied after unlocking it: the SlotFunc of the inventory locks the container too.
type slotChange struct {
	slot int
	it   item.Stack
}

// applySlotChanges sets the items of all changes passed in inv, even if a viewer panics when shown one of them.
func applySlotChanges(inv *inventory.Inventory, changes []slotChange) {
	for _, c := range changes {
		//noinspection GoDeferInLoop
		defer inv.SetItem(c.slot, c.it)
	}
}
