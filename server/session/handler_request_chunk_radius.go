package session

import (
	"fmt"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// RequestChunkRadiusHandler handles the RequestChunkRadius packet.
type RequestChunkRadiusHandler struct{}

// Handle ...
func (*RequestChunkRadiusHandler) Handle(p packet.Packet, s *Session, tx *world.Tx, c Controllable) error {
	pk := p.(*packet.RequestChunkRadius)
	if pk.ChunkRadius < 0 {
		return fmt.Errorf("chunk radius must not be negative, but got %v", pk.ChunkRadius)
	}

	radius := min(pk.ChunkRadius, s.maxChunkRadius)
	s.writePacket(&packet.ChunkRadiusUpdated{ChunkRadius: radius})
	if radius == s.chunkRadius {
		return nil
	}
	s.chunkRadius = radius
	s.chunkLoader.ChangeRadius(tx, int(radius))
	s.sendChunkPublisher(cube.PosFromVec3(c.Position()))
	return nil
}
