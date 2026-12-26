package session_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestSessionChunksDirty ensures an idle session stops sending chunks, and that anything giving it new chunks to send
// is noticed within the transaction that caused it. A missed change would stall chunks until the next command update.
func TestSessionChunksDirty(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	w, other := world.Config{Log: log}.New(), world.Config{Log: log}.New()
	t.Cleanup(func() { _ = w.Close(); _ = other.Close() })

	conn := &testConn{id: uuid.NewString(), closed: make(chan struct{})}
	s := session.Config{Log: log, MaxChunkRadius: 4, List: session.NewList(), HandleStop: func(*world.Tx, session.Controllable) {}}.New(conn)
	t.Cleanup(s.CloseConnection)
	h := world.EntitySpawnOpts{ID: uuid.MustParse(conn.id)}.New(player.Type, player.Config{Session: s, Name: "test"})
	s.SetHandle(h, skin.Skin{})

	run := func(w *world.World, f func(tx *world.Tx)) {
		t.Helper()
		if err := w.Do(f).Wait(t.Context()); err != nil {
			t.Fatalf("run transaction: %v", err)
		}
	}
	// settle waits until the session is idle and has sent the number of chunks passed.
	settle := func(step string, chunks int32) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); s.ChunksDirty() || conn.chunks.Load() < chunks; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%v: sent %v/%v chunks, dirty = %v", step, conn.chunks.Load(), chunks, s.ChunksDirty())
			}
		}
		conn.chunks.Store(0)
	}
	// change runs f with the player, which must leave its chunks dirty.
	change := func(step string, chunks int32, f func(tx *world.Tx, p *player.Player)) {
		t.Helper()
		run(w, func(tx *world.Tx) {
			e, _ := h.Entity(tx)
			if s.ChunksDirty() {
				t.Errorf("%v: session not idle before change", step)
			}
			if f(tx, e.(*player.Player)); !s.ChunksDirty() {
				t.Errorf("%v: change did not mark chunks dirty", step)
			}
		})
		settle(step, chunks)
	}

	const all, allSmall = 69, 37 // The number of chunks within a radius of 4 and 3.
	run(w, func(tx *world.Tx) { s.Spawn(tx.AddEntity(h).(*player.Player), tx) })
	settle("spawn", all)

	// Truncating coordinates would miss this step into another chunk.
	change("move", 9, func(_ *world.Tx, p *player.Player) { p.Move(mgl64.Vec3{-0.5}, 0, 0) })
	change("displace", 9, func(_ *world.Tx, p *player.Player) { p.Displace(mgl64.Vec3{1}) })
	// The world does not tick players in unloaded chunks.
	change("teleport", all, func(_ *world.Tx, p *player.Player) { p.Teleport(mgl64.Vec3{10000, 0, 10000}) })
	run(w, func(tx *world.Tx) {
		e, _ := h.Entity(tx)
		if e.(*player.Player).Move(mgl64.Vec3{}, 90, 0); s.ChunksDirty() {
			t.Error("rotating marked chunks dirty")
		}
	})

	change("change radius", 0, func(tx *world.Tx, p *player.Player) {
		if err := new(session.RequestChunkRadiusHandler).Handle(&packet.RequestChunkRadius{ChunkRadius: 3}, s, tx, p); err != nil {
			t.Errorf("change radius: %v", err)
		}
	})
	change("expand radius", all-allSmall, func(tx *world.Tx, p *player.Player) {
		if err := new(session.RequestChunkRadiusHandler).Handle(&packet.RequestChunkRadius{ChunkRadius: 4}, s, tx, p); err != nil {
			t.Errorf("expand radius: %v", err)
		}
	})
	change("add at unviewed position", all, func(tx *world.Tx, p *player.Player) {
		tx.AddEntityAt(tx.RemoveEntity(p), mgl64.Vec3{-10000, 0, -10000})
	})

	// other has no viewers and so does not tick until the session switches to it.
	run(w, func(tx *world.Tx) {
		e, _ := h.Entity(tx)
		tx.RemoveEntity(e)
	})
	run(other, func(tx *world.Tx) {
		if tx.AddEntity(h); !s.ChunksDirty() {
			t.Error("switch world: change did not mark chunks dirty")
		}
	})
	settle("switch world", all)
}

// testConn is a session.Conn that counts chunks written and never reads any packets.
type testConn struct {
	id     string
	chunks atomic.Int32 // Number of chunks written.
	closed chan struct{}
	once   sync.Once
}

func (c *testConn) IdentityData() login.IdentityData {
	return login.IdentityData{Identity: c.id, DisplayName: "test"}
}
func (*testConn) ClientData() login.ClientData { return login.ClientData{} }
func (*testConn) ClientCacheEnabled() bool     { return false }
func (*testConn) ChunkRadius() int             { return 4 }
func (*testConn) Latency() time.Duration       { return 0 }
func (*testConn) Flush() error                 { return nil }
func (*testConn) RemoteAddr() net.Addr         { return &net.UDPAddr{} }
func (*testConn) StartGameContext(context.Context, minecraft.GameData) error {
	return nil
}

func (c *testConn) WritePacket(pk packet.Packet) error {
	if _, ok := pk.(*packet.LevelChunk); ok {
		c.chunks.Add(1)
	}
	return nil
}

func (c *testConn) ReadPacket() (packet.Packet, error) {
	<-c.closed
	return nil, io.EOF
}

func (c *testConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
