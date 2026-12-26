package session

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// testConn is a Conn that passes sub-chunks written to it to a channel.
type testConn struct {
	Conn
	subChunks chan *packet.SubChunk
}

func (testConn) IdentityData() login.IdentityData { return login.IdentityData{} }
func (testConn) ClientCacheEnabled() bool         { return false }
func (testConn) ChunkRadius() int                 { return 1 }
func (testConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (testConn) Close() error                     { return nil }
func (c testConn) WritePacket(pk packet.Packet) error {
	if sub, ok := pk.(*packet.SubChunk); ok {
		c.subChunks <- sub
	}
	return nil
}

// testControllable implements the methods of Controllable used when switching worlds.
type testControllable struct {
	Controllable
	h *world.EntityHandle
}

func (c testControllable) H() *world.EntityHandle { return c.h }
func (testControllable) Position() mgl64.Vec3     { return mgl64.Vec3{} }
func (testControllable) Rotation() cube.Rotation  { return cube.Rotation{} }

// TestPacketsBeforeWorldSwitch checks that packets handled between the player entering a World and the next chunk tick
// do not use the chunks of the World that the player left, and that a chunk radius requested then is not lost.
func TestPacketsBeforeWorldSwitch(t *testing.T) {
	nether, overworld := world.Config{Dim: world.Nether}.New(), world.New()
	defer nether.Close()
	defer overworld.Close()

	conn := testConn{subChunks: make(chan *packet.SubChunk, 1)}
	s := Config{MaxChunkRadius: 4}.New(conn)
	defer s.CloseConnection()
	c := testControllable{h: new(world.EntityHandle)}

	run := func(w *world.World, f func(tx *world.Tx)) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second*5)
		defer cancel()
		if err := w.Do(f).Wait(ctx); err != nil {
			t.Fatalf("run transaction: %v", err)
		}
	}
	waitForChunk := func(w *world.World, pos world.ChunkPos) {
		t.Helper()
		for deadline := time.Now().Add(time.Second * 5); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			run(w, func(tx *world.Tx) { s.sendChunks(tx, c) })
			if _, ok := s.chunkLoader.Chunk(pos); ok {
				return
			}
		}
		t.Fatalf("chunk %v was not loaded", pos)
	}
	handle := func(pk packet.Packet) {
		t.Helper()
		run(overworld, func(tx *world.Tx) {
			if err := s.handlePacket(pk, tx, c); err != nil {
				t.Error(err)
			}
		})
	}

	// The client has not yet responded to the dimension change to the Nether when the player returns to the Overworld.
	s.chunkLoader = world.NewLoader(1, nether, s)
	run(nether, func(*world.Tx) { s.changeDimension(1, false, c) })
	waitForChunk(nether, world.ChunkPos{})

	// Sub-chunk 15 exists in the Overworld, but is out of bounds for a column of the Nether.
	handle(&packet.SubChunkRequest{Position: protocol.SubChunkPos{0, 15, 0}, Offsets: []protocol.SubChunkOffset{{}}})
	select {
	case pk := <-conn.subChunks:
		if res := pk.SubChunkEntries[0].Result; res != protocol.SubChunkResultChunkNotFound {
			t.Fatalf("sub-chunk result = %v, want chunk not found", res)
		}
	case <-time.After(time.Second * 5):
		t.Fatal("no response to sub-chunk request")
	}

	handle(&packet.RequestChunkRadius{ChunkRadius: 2})
	handle(&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd, LoadingScreenID: protocol.Option(uint32(1))})

	// Chunk 2, 0 is only within the radius requested above.
	waitForChunk(overworld, world.ChunkPos{2, 0})
	if s.chunkLoader.World() != overworld {
		t.Fatal("chunk loader did not follow the player to the new world")
	}
}
