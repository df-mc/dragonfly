package session

import (
	"fmt"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"time"
)

// PlayerSkinHandler handles the PlayerSkin packet.
type PlayerSkinHandler struct{}

// Handle ...
func (PlayerSkinHandler) Handle(p packet.Packet, s *Session, _ *world.Tx, c Controllable) error {
	pk := p.(*packet.PlayerSkin)

	if time.Since(s.lastSkinChange) < time.Second {
		// Resend the current skin so that the client does not keep one that others can't see. This is done only once
		// per change, because the skin sent may be far larger than the packet received.
		if !s.skinResent {
			s.skinResent = true
			s.ViewSkin(c)
		}
		return nil
	}
	s.lastSkinChange, s.skinResent = time.Now(), false

	playerSkin, err := protocolToSkin(pk.Skin)
	if err != nil {
		return fmt.Errorf("error decoding skin: %w", err)
	}

	c.SetSkin(playerSkin)

	return nil
}
