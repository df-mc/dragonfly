package session

import (
	"maps"
	"slices"

	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// ClientCacheBlobStatusHandler handles the ClientCacheBlobStatus packet.
type ClientCacheBlobStatusHandler struct {
}

// Handle ...
func (c *ClientCacheBlobStatusHandler) Handle(p packet.Packet, s *Session, _ *world.Tx, _ Controllable) error {
	pk := p.(*packet.ClientCacheBlobStatus)

	resp := &packet.ClientCacheMissResponse{Blobs: make([]protocol.CacheBlob, 0, len(pk.MissHashes))}
	resolved := make(map[uint64]struct{}, len(pk.HitHashes)+len(pk.MissHashes))

	// Hashes without a pending blob are expected to happen sometimes, for example when we send the same block storage
	// or biomes a lot of times in a short timeframe. There is no need to log this, it'll just cause unnecessary noise
	// that doesn't actually aid in terms of information.
	s.blobMu.Lock()
	for _, hit := range pk.HitHashes {
		if _, ok := s.blobs[hit]; ok {
			delete(s.blobs, hit)
			resolved[hit] = struct{}{}
		}
	}
	for _, miss := range pk.MissHashes {
		if blob, ok := s.blobs[miss]; ok {
			delete(s.blobs, miss)
			resolved[miss] = struct{}{}
			resp.Blobs = append(resp.Blobs, protocol.CacheBlob{Hash: miss, Payload: blob})
		}
	}
	c.resolveBlobs(resolved, s)
	s.blobMu.Unlock()

	if len(resp.Blobs) > 0 {
		s.writePacket(resp)
	}
	return nil
}

// resolveBlobs removes the blob hashes from all open chunk transactions of the session passed, closing those that have
// no hashes left. It assumes s.blobMu is locked upon calling.
func (c *ClientCacheBlobStatusHandler) resolveBlobs(hashes map[uint64]struct{}, s *Session) {
	if len(hashes) == 0 {
		return
	}
	s.openChunkTransactions = slices.DeleteFunc(s.openChunkTransactions, func(transaction map[uint64]struct{}) bool {
		maps.DeleteFunc(transaction, func(hash uint64, _ struct{}) bool {
			_, ok := hashes[hash]
			return ok
		})
		return len(transaction) == 0
	})
}
