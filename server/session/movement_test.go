package session

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"math"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// testEntityType is an EntityType with a network offset, like that of players.
type testEntityType struct{ world.EntityType }

func (testEntityType) EncodeEntity() string        { return "dragonfly:test" }
func (testEntityType) BBox(world.Entity) cube.BBox { return cube.Box(-0.3, 0, -0.3, 0.3, 1.8, 0.3) }
func (testEntityType) NetworkOffset() float64      { return 1.62 }
func (testEntityType) Open(_ *world.Tx, h *world.EntityHandle, _ *world.EntityData) world.Entity {
	return testEntity{h: h}
}

type testEntityConfig struct{}

func (testEntityConfig) Apply(*world.EntityData) {}

type testEntity struct{ h *world.EntityHandle }

func newTestEntity() testEntity {
	return testEntity{h: world.NewEntity(testEntityType{}, testEntityConfig{})}
}

func (e testEntity) Close() error           { return nil }
func (e testEntity) H() *world.EntityHandle { return e.h }
func (testEntity) Position() mgl64.Vec3     { return mgl64.Vec3{} }
func (testEntity) Rotation() cube.Rotation  { return cube.Rotation{} }

// testPlayer is a Controllable that only has a handle.
type testPlayer struct {
	Controllable
	h *world.EntityHandle
}

func (p testPlayer) H() *world.EntityHandle { return p.h }

// testConn is a Conn that records packets passed to WritePacket and slices passed to Write in the order received.
type testConn struct {
	Conn
	mu     sync.Mutex
	writes []any
}

func (*testConn) IdentityData() login.IdentityData { return login.IdentityData{} }
func (*testConn) ClientCacheEnabled() bool         { return false }
func (*testConn) ChunkRadius() int                 { return 0 }
func (*testConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (*testConn) Close() error                     { return nil }

func (c *testConn) WritePacket(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, pk)
	return nil
}

func (c *testConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, b)
	return len(b), nil
}

// waitFor waits for a packet for which f returns true and returns everything written up to and including it.
func (c *testConn) waitFor(t *testing.T, f func(pk packet.Packet) bool) []any {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		c.mu.Lock()
		writes := slices.Clone(c.writes)
		c.mu.Unlock()
		if i := slices.IndexFunc(writes, func(w any) bool {
			pk, ok := w.(packet.Packet)
			return ok && f(pk)
		}); i != -1 {
			return writes[:i+1]
		}
	}
	t.Fatal("packet was not written")
	return nil
}

var testLog = slog.New(slog.DiscardHandler)

// newTestSession returns a Session on conn that controls the entity returned.
func newTestSession(t *testing.T, conn Conn, list *List) (*Session, testEntity) {
	s := Config{Log: testLog, List: list}.New(conn)
	t.Cleanup(s.CloseConnection)
	e := newTestEntity()
	s.SetHandle(e.h, skin.New(64, 64))
	return s, e
}

// oldProtocol is a Protocol that differs from the latest in the flags of movement packets.
type oldProtocol struct{ minecraft.Protocol }

func (oldProtocol) ID() int32 { return 1 }
func (oldProtocol) ConvertFromLatest(pk packet.Packet, _ *minecraft.Conn) []packet.Packet {
	if m, ok := pk.(*packet.MoveActorAbsolute); ok {
		m.Flags |= packet.MoveFlagForceMove
	}
	return []packet.Packet{pk}
}

// interceptConn is a Conn that intercepts packets, such as those used by plugins.
type interceptConn struct {
	*minecraft.Conn
	intercepted chan packet.Packet
}

func (c interceptConn) WritePacket(pk packet.Packet) error {
	if _, ok := pk.(*packet.MoveActorAbsolute); ok {
		c.intercepted <- pk
	}
	return c.Conn.WritePacket(pk)
}

// testNetwork is an in-memory minecraft.Network on which connections may be both dialled and accepted.
type testNetwork struct {
	minecraft.Network
	conns chan net.Conn
}

func (n testNetwork) DialContext(context.Context, string) (net.Conn, error) {
	a, b, closed := make(chan []byte, 64), make(chan []byte, 64), make(chan struct{})
	closeFunc := sync.OnceFunc(func() { close(closed) })
	n.conns <- testNetConn{in: a, out: b, closed: closed, closeFunc: closeFunc}
	return testNetConn{in: b, out: a, closed: closed, closeFunc: closeFunc}, nil
}

func (n testNetwork) Listen(string) (minecraft.NetworkListener, error) { return n, nil }
func (testNetwork) ID() int64                                          { return 0 }
func (testNetwork) PongData([]byte)                                    {}
func (testNetwork) Addr() net.Addr                                     { return &net.UDPAddr{} }
func (testNetwork) Close() error                                       { return nil }

func (n testNetwork) Accept() (net.Conn, error) {
	if conn, ok := <-n.conns; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}

// testNetConn is one end of an in-memory connection that preserves packet boundaries.
type testNetConn struct {
	net.Conn
	in, out   chan []byte
	closed    chan struct{}
	closeFunc func()
}

func (testNetConn) LocalAddr() net.Addr  { return &net.UDPAddr{} }
func (testNetConn) RemoteAddr() net.Addr { return &net.UDPAddr{} }

func (c testNetConn) Close() error {
	c.closeFunc()
	return nil
}

func (c testNetConn) ReadPacket() ([]byte, error) {
	select {
	case b := <-c.in:
		return b, nil
	case <-c.closed:
		return nil, net.ErrClosed
	}
}

func (c testNetConn) Write(b []byte) (int, error) {
	select {
	case c.out <- slices.Clone(b):
		return len(b), nil
	case <-c.closed:
		return 0, net.ErrClosed
	}
}

// dialTestConn returns both ends of a connection that uses the protocol passed.
func dialTestConn(t *testing.T, proto minecraft.Protocol) (server, client *minecraft.Conn) {
	t.Helper()
	network := testNetwork{conns: make(chan net.Conn, 1)}
	l, err := minecraft.ListenConfig{
		AuthenticationDisabled: true,
		AcceptedProtocols:      []minecraft.Protocol{oldProtocol{minecraft.DefaultProtocol}},
	}.ListenNetwork(network, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(network.conns) })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	spawned := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			server = c.(*minecraft.Conn)
			err = server.StartGameContext(ctx, minecraft.GameData{})
		}
		spawned <- err
	}()
	dialer := minecraft.Dialer{Protocol: proto, DisablePortFollowing: true}
	if client, err = dialer.DialContextNetwork(ctx, network, "127.0.0.1:19132"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-spawned; err != nil {
		t.Fatal(err)
	}
	return server, client
}

// readMovement returns the bytes of the next movement packet received by the client.
func readMovement(t *testing.T, client *minecraft.Conn) []byte {
	t.Helper()
	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		b, err := client.ReadBytes()
		if err != nil {
			t.Fatal(err)
		}
		var h packet.Header
		if err := h.Read(bytes.NewBuffer(b)); err != nil {
			t.Fatal(err)
		}
		if h.PacketID == packet.IDMoveActorAbsolute {
			return slices.Clone(b)
		}
	}
}

// TestMovementWireFormat checks that clients receive the bytes that WritePacket produces, and that connections that
// convert or intercept packets are never bypassed.
func TestMovementWireFormat(t *testing.T) {
	for name, test := range map[string]struct {
		proto     minecraft.Protocol
		intercept bool
		raw       bool
	}{
		"latest protocol": {proto: minecraft.DefaultProtocol, raw: true},
		"custom protocol": {proto: oldProtocol{minecraft.DefaultProtocol}},
		"embedded conn":   {proto: minecraft.DefaultProtocol, intercept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, client := dialTestConn(t, test.proto)
			var (
				conn        Conn = server
				intercepted      = make(chan packet.Packet, 8)
			)
			if test.intercept {
				conn = interceptConn{Conn: server, intercepted: intercepted}
			}
			s, self := newTestSession(t, conn, NewList())
			if (s.rawConn != nil) != test.raw {
				t.Fatalf("rawConn = %v, want encoded packets supported = %v", s.rawConn, test.raw)
			}
			e := newTestEntity()
			s.ViewEntity(e)

			pos, rot := mgl64.Vec3{-1234.56, 71.2, 98765.4}, cube.Rotation{-170.5, 45.25}
			for _, m := range []struct {
				e       testEntity
				id      uint64
				flags   byte
				viewing func(world.Entity, mgl64.Vec3, cube.Rotation, bool)
			}{
				{e: e, id: world_handleRuntimeID(e.h), flags: packet.MoveFlagOnGround, viewing: s.ViewEntityMovement},
				{e: e, id: world_handleRuntimeID(e.h), flags: packet.MoveFlagOnGround | packet.MoveFlagTeleport, viewing: s.ViewEntityDisplacement},
				{e: self, id: selfEntityRuntimeID, flags: packet.MoveFlagOnGround, viewing: s.ViewEntityMovement},
			} {
				m.viewing(m.e, pos, rot, true)
				got := readMovement(t, client)

				_ = server.WritePacket(&packet.MoveActorAbsolute{
					EntityRuntimeID: m.id,
					Flags:           m.flags,
					Position:        vec64To32(pos.Add(mgl64.Vec3{0, 1.62})),
					Rotation:        vec64To32(mgl64.Vec3{45.25, -170.5, -170.5}),
				})
				if want := readMovement(t, client); !bytes.Equal(got, want) {
					t.Fatalf("client received %x, want %x", got, want)
				}
				if test.intercept && len(intercepted) != 1 {
					t.Fatalf("intercepted %v movements, want 1", len(intercepted))
				} else if test.intercept {
					<-intercepted
				}
			}
		})
	}
}

// TestMovementOrder checks that viewers of concurrently moving entities receive every movement in order, after the
// entity is added and before it is removed, while sharing the encoded bytes.
func TestMovementOrder(t *testing.T) {
	const viewerCount, entityCount, moves = 8, 6, 200

	conns, viewers := make([]*testConn, viewerCount), make([]world.Viewer, viewerCount)
	for i := range viewers {
		conns[i] = &testConn{}
		// Every session has its own list, like those of independent servers.
		s, _ := newTestSession(t, conns[i], NewList())
		if i != 0 {
			s.rawConn = conns[i]
		}
		viewers[i] = s
	}
	var (
		wg       sync.WaitGroup
		entities = make([]testEntity, entityCount)
	)
	for i := range entities {
		entities[i] = newTestEntity()
		wg.Go(func() {
			for _, v := range viewers {
				v.ViewEntity(entities[i])
			}
			for x := range moves {
				for _, v := range viewers {
					v.ViewEntityMovement(entities[i], mgl64.Vec3{float64(x)}, cube.Rotation{}, false)
				}
			}
			for _, v := range viewers {
				v.HideEntity(entities[i])
			}
		})
	}
	wg.Wait()

	shared := map[*byte]int{}
	for i, conn := range conns {
		viewers[i].ViewTime(math.MaxInt32)
		next := map[uint64]int{}
		for _, w := range conn.waitFor(t, func(pk packet.Packet) bool {
			time, ok := pk.(*packet.SetTime)
			return ok && time.Time == math.MaxInt32
		}) {
			var (
				id   uint64
				move int
			)
			switch w := w.(type) {
			case []byte:
				// Header (1 byte), runtime ID, flags (1 byte) and position.
				var n int
				id, n = binary.Uvarint(w[1:])
				move = int(math.Float32frombits(binary.LittleEndian.Uint32(w[2+n:])))
				shared[&w[0]]++
			case *packet.MoveActorAbsolute:
				id, move = w.EntityRuntimeID, int(w.Position[0])
			case *packet.AddActor:
				if _, ok := next[w.EntityRuntimeID]; ok {
					t.Fatalf("viewer %v: entity %v added after another of its packets", i, w.EntityRuntimeID)
				}
				next[w.EntityRuntimeID] = 0
				continue
			case *packet.RemoveActor:
				if id = uint64(w.EntityUniqueID); next[id] != moves {
					t.Fatalf("viewer %v: entity %v removed after %v movements, want %v", i, id, next[id], moves)
				}
				next[id] = -1
				continue
			default:
				continue
			}
			if want, ok := next[id]; !ok || move != want {
				t.Fatalf("viewer %v: entity %v moved to %v, want %v (added: %v)", i, id, move, want, ok)
			}
			next[id]++
		}
		for _, e := range entities {
			if next[world_handleRuntimeID(e.h)] != -1 {
				t.Fatalf("viewer %v: entity %v was not removed", i, world_handleRuntimeID(e.h))
			}
		}
	}
	if len(shared) != entityCount*moves {
		t.Fatalf("encoded %v movements, want %v", len(shared), entityCount*moves)
	}
	for _, n := range shared {
		if n != viewerCount-1 {
			t.Fatalf("encoded movement was sent to %v viewers, want %v", n, viewerCount-1)
		}
	}
}

// TestEntityRuntimeIDs checks that all other sessions know an entity by the same runtime ID, and that a client can only
// refer to entities that are currently shown to it.
func TestEntityRuntimeIDs(t *testing.T) {
	list := NewList()
	a, entA := newTestSession(t, &testConn{}, list)
	b, entB := newTestSession(t, &testConn{}, list)
	c, _ := newTestSession(t, &testConn{}, NewList())
	mob := newTestEntity()

	resolves := func(s *Session, id uint64, want *world.EntityHandle) {
		t.Helper()
		if got, _ := s.entityFromRuntimeID(id); got != want {
			t.Fatalf("runtime ID %v resolved to %p, want %p", id, got, want)
		}
	}
	idA, idMob := world_handleRuntimeID(entA.h), world_handleRuntimeID(mob.h)
	if idA <= selfEntityRuntimeID || idMob <= selfEntityRuntimeID || idA == idMob {
		t.Fatalf("invalid runtime IDs %v and %v", idA, idMob)
	}
	if got := a.entityRuntimeID(entA); got != selfEntityRuntimeID {
		t.Fatalf("session has runtime ID %v for its own entity, want %v", got, selfEntityRuntimeID)
	}
	resolves(a, selfEntityRuntimeID, entA.h)
	resolves(a, idA, nil)

	// Players in the player list are known, but can't be interacted with until they are shown.
	if got := b.entityRuntimeID(entA); got != idA {
		t.Fatalf("session has runtime ID %v for a listed player, want %v", got, idA)
	}
	resolves(b, idA, nil)
	resolves(a, world_handleRuntimeID(entB.h), nil)

	for _, e := range []testEntity{entA, mob} {
		id := world_handleRuntimeID(e.h)
		hidden := world.Entity(e)
		if e == entA {
			hidden = testPlayer{h: e.h}
		}
		b.ViewEntity(e)
		if got := b.entityRuntimeID(e); got != id {
			t.Fatalf("session has runtime ID %v for a shown entity, want %v", got, id)
		}
		resolves(b, id, e.h)
		// A session of another server does not view the entity, even though the ID is valid in the process.
		resolves(c, id, nil)

		b.StopShowingEntity(hidden)
		resolves(b, id, nil)
		b.ViewEntity(e)
		resolves(b, id, nil)
		b.StartShowingEntity(e)
		resolves(b, id, e.h)

		b.HideEntity(hidden)
		resolves(b, id, nil)
	}
	if got := b.entityRuntimeID(entA); got != idA {
		t.Fatalf("session has runtime ID %v for a listed player after hiding it, want %v", got, idA)
	}
	resolves(b, selfEntityRuntimeID, entB.h)
}
