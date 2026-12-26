package session

import (
	"fmt"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"time"
)

// PlayerSkinHandler handles the PlayerSkin packet.
type PlayerSkinHandler struct {
	lastChange time.Time
}

// Handle ...
func (h *PlayerSkinHandler) Handle(p packet.Packet, _ *Session, _ *world.Tx, c Controllable) error {
	pk := p.(*packet.PlayerSkin)

	if time.Since(h.lastChange) < time.Second {
		return nil
	}
	h.lastChange = time.Now()

	playerSkin, err := protocolToSkin(pk.Skin)
	if err != nil {
		return fmt.Errorf("error decoding skin: %w", err)
	}

	c.SetSkin(playerSkin)

	return nil
}
