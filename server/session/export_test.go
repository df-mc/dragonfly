package session

import (
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// OpenVirtualContainer opens an inventory that is not backed by a block, setting the same fields as menu libraries do.
func (s *Session) OpenVirtualContainer(inv *inventory.Inventory) {
	s.openedWindowID.Store(uint32(s.nextWindowID()))
	s.openedPos.Store(&cube.Pos{})
	s.openedWindow.Store(inv)
	s.openedContainerID.Store(protocol.ContainerTypeContainer)
	s.containerOpened.Store(true)
}
