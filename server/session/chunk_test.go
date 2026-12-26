package session

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type cacheTestConn struct {
	cacheEnabled bool
}

func (cacheTestConn) Close() error                       { return nil }
func (cacheTestConn) IdentityData() login.IdentityData   { return login.IdentityData{} }
func (cacheTestConn) ClientData() login.ClientData       { return login.ClientData{} }
func (c cacheTestConn) ClientCacheEnabled() bool         { return c.cacheEnabled }
func (cacheTestConn) ChunkRadius() int                   { return 4 }
func (cacheTestConn) Latency() time.Duration             { return 0 }
func (cacheTestConn) Flush() error                       { return nil }
func (cacheTestConn) RemoteAddr() net.Addr               { return &net.UDPAddr{} }
func (cacheTestConn) ReadPacket() (packet.Packet, error) { return nil, io.EOF }
func (cacheTestConn) WritePacket(packet.Packet) error    { return nil }
func (cacheTestConn) StartGameContext(context.Context, minecraft.GameData) error {
	return nil
}

func newBlobCacheTestWorld(t *testing.T) *world.World {
	t.Helper()
	world.DefaultBlockRegistry.Finalize()
	w := world.Config{
		Log:         slog.New(slog.DiscardHandler),
		ReadOnly:    true,
		Synchronous: true,
	}.New()
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestSessionChunkBurstAtBlobLimit(t *testing.T) {
	t.Parallel()

	w := newBlobCacheTestWorld(t)
	rid := world.DefaultBlockRegistry.BlockRuntimeID(block.Stone{})

	const burst = 32
	var logs bytes.Buffer
	s := &Session{
		conf:            Config{Log: slog.New(slog.NewTextHandler(&logs, nil))},
		conn:            cacheTestConn{cacheEnabled: true},
		packets:         make(chan packet.Packet, burst+8),
		closeBackground: make(chan struct{}),
		blobs:           make(map[uint64][]byte, pendingBlobThreshold),
	}
	for i := range uint64(pendingBlobThreshold) {
		s.blobs[i] = []byte{byte(i)}
	}

	c := chunk.New(world.DefaultBlockRegistry, world.Overworld.Range())
	c.SetBlock(0, 0, 0, 0, rid)
	biomes := chunk.EncodeBiomes(c, chunk.NetworkEncoding)
	inlineBiomes := append(append([]byte(nil), biomes...), 0)
	limit := protocol.Option(int32(c.HighestFilledSubChunk()))

	// Burst of columns at the pending blob limit must fall back to inline without dropping columns, opening
	// transactions for unsent hashes, or logging errors.
	for x := range int32(burst) {
		s.ViewChunk(world.ChunkPos{x, -3}, world.Overworld, nil, c)
	}
	if n := len(s.openChunkTransactions); n != 0 {
		t.Fatalf("opened %d transactions for unsent hashes, want 0", n)
	}
	if n := len(s.packets); n != burst {
		t.Fatalf("sent %d of %d columns", n, burst)
	}
	for x := range int32(burst) {
		pk := (<-s.packets).(*packet.LevelChunk)
		if pk.Position != (protocol.ChunkPos{x, -3}) || pk.SubChunkCount != 0 || pk.SubChunkLimit != limit ||
			pk.CacheEnabled || len(pk.BlobHashes) != 0 || !bytes.Equal(pk.RawPayload, inlineBiomes) {
			t.Fatalf("column %d missing inline biomes or request metadata: %+v", x, pk)
		}
	}

	// An already-pending hash may still be advertised without growing s.blobs.
	existingHash := xxhash.Sum64(biomes)
	delete(s.blobs, 0)
	s.blobs[existingHash] = biomes
	s.ViewChunk(world.ChunkPos{burst, -3}, world.Overworld, nil, c)
	if len(s.blobs) != pendingBlobThreshold {
		t.Fatalf("pending blobs grew to %d, want %d", len(s.blobs), pendingBlobThreshold)
	}
	if pk := (<-s.packets).(*packet.LevelChunk); !pk.CacheEnabled || len(pk.BlobHashes) != 1 || pk.BlobHashes[0] != existingHash || !bytes.Equal(pk.RawPayload, []byte{0}) {
		t.Fatalf("already-pending biome hash was not reused: %+v", pk)
	}

	// ViewSubChunks must also fall back to inline without opening a chunk transaction when all entries are new
	// hashes at the pending blob limit.
	var (
		subChunkInd int
		subChunkRaw []byte
	)
	if err := w.Do(func(tx *world.Tx) {
		tx.SetBlock(cube.Pos{0, 0, 0}, block.Stone{}, nil)
		s.chunkLoader = world.NewLoader(1, w, world.NopViewer{})
		s.chunkLoader.Load(tx, 1)
		col, ok := s.chunkLoader.Chunk(world.ChunkPos{0, 0})
		if !ok {
			t.Fatal("chunk (0, 0) not loaded")
		}
		subChunkInd = int(col.SubIndex(0))
		subChunkRaw = chunk.EncodeSubChunk(col.Chunk, chunk.NetworkEncoding, subChunkInd)
		s.ViewSubChunks(world.SubChunkPos{0, 0, 0}, []protocol.SubChunkOffset{{0, 0, 0}}, tx)
	}).Wait(t.Context()); err != nil {
		t.Fatalf("ViewSubChunks at blob limit: %v", err)
	}
	if n := len(s.openChunkTransactions); n != 0 {
		t.Fatalf("ViewSubChunks opened %d transactions for an all-inline reply, want 0", n)
	}
	subPk := (<-s.packets).(*packet.SubChunk)
	if !subPk.CacheEnabled || len(subPk.SubChunkEntries) != 1 {
		t.Fatalf("unexpected sub-chunk reply: %+v", subPk)
	}
	entry := subPk.SubChunkEntries[0]
	if _, cached := entry.BlobHash.Value(); cached {
		t.Fatal("advertised an untracked sub-chunk hash at blob limit")
	}
	if raw, ok := entry.RawPayload.Value(); !ok || !bytes.Equal(raw, subChunkRaw) {
		t.Fatalf("sub-chunk inline payload mismatch: ok=%v len=%d want=%d", ok, len(raw), len(subChunkRaw))
	}
	if logs.Len() != 0 {
		t.Fatalf("logged unexpected errors while blob cache was full: %s", logs.String())
	}

	// After a client acknowledgement frees space, both ViewChunk and ViewSubChunks resume advertising new hashes.
	delete(s.blobs, existingHash)
	s.blobs[0] = []byte{0}
	status := &packet.ClientCacheBlobStatus{HitHashes: []uint64{0}}
	if err := (&ClientCacheBlobStatusHandler{}).Handle(status, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s.ViewChunk(world.ChunkPos{burst + 1, -3}, world.Overworld, nil, c)
	pk := (<-s.packets).(*packet.LevelChunk)
	if !pk.CacheEnabled || len(pk.BlobHashes) != 1 || !bytes.Equal(s.blobs[pk.BlobHashes[0]], biomes) {
		t.Fatalf("biome caching did not resume after acknowledgement: %+v", pk)
	}

	// Free one more slot and verify ViewSubChunks resumes caching and opens a transaction.
	if err := (&ClientCacheBlobStatusHandler{}).Handle(&packet.ClientCacheBlobStatus{HitHashes: []uint64{1}}, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.Do(func(tx *world.Tx) {
		s.ViewSubChunks(world.SubChunkPos{0, 0, 0}, []protocol.SubChunkOffset{{0, 0, 0}}, tx)
	}).Wait(t.Context()); err != nil {
		t.Fatalf("ViewSubChunks after acknowledgement: %v", err)
	}
	if n := len(s.openChunkTransactions); n != 1 {
		t.Fatalf("ViewSubChunks opened %d transactions after acknowledgement, want 1", n)
	}
	subPk = (<-s.packets).(*packet.SubChunk)
	if hash, cached := subPk.SubChunkEntries[0].BlobHash.Value(); !cached || !bytes.Equal(s.blobs[hash], subChunkRaw) {
		t.Fatalf("sub-chunk caching did not resume after acknowledgement: %+v", subPk.SubChunkEntries[0])
	}
}
