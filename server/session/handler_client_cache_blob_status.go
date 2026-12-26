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
	if blobs := c.resolveStatus(pk, s); len(blobs) > 0 {
		s.writePacket(&packet.ClientCacheMissResponse{Blobs: blobs})
	}
	return nil
}

// resolveStatus resolves all pending blobs that the client sent the status of and returns the blobs that it misses.
func (c *ClientCacheBlobStatusHandler) resolveStatus(pk *packet.ClientCacheBlobStatus, s *Session) []protocol.CacheBlob {
	s.blobMu.Lock()
	defer s.blobMu.Unlock()

	// Hashes without a pending blob are expected to happen sometimes, for example when we send the same block storage
	// or biomes a lot of times in a short timeframe. There is no need to log this, it'll just cause unnecessary noise
	// that doesn't actually aid in terms of information.
	if len(s.blobs) == 0 {
		return nil
	}
	missing := make([]protocol.CacheBlob, 0, min(len(pk.MissHashes), len(s.blobs)))
	resolved := make(map[uint64]struct{}, min(len(pk.HitHashes)+len(pk.MissHashes), len(s.blobs)))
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
			missing = append(missing, protocol.CacheBlob{Hash: miss, Payload: blob})
		}
	}
	c.closeTransactions(resolved, s)
	return missing
}

// closeTransactions removes the blob hashes from all open chunk transactions of the session passed, closing those that
// have no hashes left. It assumes s.blobMu is locked upon calling.
func (c *ClientCacheBlobStatusHandler) closeTransactions(hashes map[uint64]struct{}, s *Session) {
	if len(hashes) == 0 {
		return
	}
	s.openChunkTransactions = slices.DeleteFunc(s.openChunkTransactions, func(transaction map[uint64]struct{}) bool {
		if len(hashes) < len(transaction) {
			// Clients may send few hashes at a time, so don't go through every large transaction for each of them.
			for hash := range hashes {
				delete(transaction, hash)
			}
			return false
		}
		maps.DeleteFunc(transaction, func(hash uint64, _ struct{}) bool {
			_, ok := hashes[hash]
			return ok
		})
		return len(transaction) == 0
	})
}
