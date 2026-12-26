package session

import (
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
// do not use the chunks of the World that the player left.
func TestPacketsBeforeWorldSwitch(t *testing.T) {
	nether, overworld := world.Config{Dim: world.Nether}.New(), world.New()
	defer nether.Close()
	defer overworld.Close()

	conn := testConn{subChunks: make(chan *packet.SubChunk, 1)}
	s := Config{MaxChunkRadius: 4}.New(conn)
	defer s.CloseConnection()
	c := testControllable{h: new(world.EntityHandle)}

	s.chunkLoader = world.NewLoader(1, nether, s)
	loadCentre := func(w *world.World) {
		t.Helper()
		for deadline := time.Now().Add(time.Second * 5); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			<-w.Do(func(tx *world.Tx) { s.chunkLoader.Load(tx, 1) }).Done()
			if _, ok := s.chunkLoader.Chunk(world.ChunkPos{}); ok {
				return
			}
		}
		t.Fatal("chunk was not loaded")
	}
	loadCentre(nether)

	handle := func(pk packet.Packet) {
		t.Helper()
		task := overworld.Do(func(tx *world.Tx) {
			if err := s.handlePacket(pk, tx, c); err != nil {
				t.Error(err)
			}
		})
		<-task.Done()
		if err := task.Err(); err != nil {
			t.Fatalf("handle %T: %v", pk, err)
		}
	}
	// Sub-chunk 15 exists in the Overworld, but is out of bounds for a column of the Nether.
	handle(&packet.SubChunkRequest{Position: protocol.SubChunkPos{0, 15, 0}, Offsets: []protocol.SubChunkOffset{{}}})
	if res := (<-conn.subChunks).SubChunkEntries[0].Result; res != protocol.SubChunkResultChunkNotFound {
		t.Fatalf("sub-chunk result = %v, want chunk not found", res)
	}

	handle(&packet.RequestChunkRadius{ChunkRadius: 0})
	if s.chunkLoader.World() != overworld {
		t.Fatal("chunk radius was requested from the world that the player left")
	}
	loadCentre(overworld)
}
