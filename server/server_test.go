package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/text/language"
)

// A second login must never load player data that the first one still uses.
func TestLoginRefusedWhilePlayerDataInUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := chat.New()
		srv, l, prov := newTestServer(t, Config{Chat: c, QuitMessage: chat.MessageQuit})
		id := uuid.New()
		refused := func(when string) {
			t.Helper()
			loads := prov.loadCount()
			if conn := l.join(id); !conn.isClosed() || prov.loadCount() != loads {
				t.Fatalf("login %v: refused = %v, extra loads = %v", when, conn.isClosed(), prov.loadCount()-loads)
			}
		}

		prov.gate = make(chan struct{})
		first := l.join(id)
		refused("during load")
		close(prov.gate)
		synctest.Wait()
		refused("while online")

		prov.gate = make(chan struct{})
		h, _ := srv.Player(id)
		player.Do(h, func(_ *world.Tx, p *player.Player) {
			p.AddExperience(100)
			p.Disconnect("bye")
		})
		synctest.Wait()
		refused("during save")

		// The quit message is sent after saving, but before the session leaves
		// the player list.
		var closing *testConn
		c.Subscribe(subscriber{f: func() {
			if closing == nil {
				closing = newTestConn(id)
				l.conns <- closing
				time.Sleep(time.Second)
			}
		}})
		close(prov.gate)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if closing == nil || !closing.isClosed() {
			t.Fatal("login before the session finished closing was not refused")
		}

		if second := l.join(id); !first.isClosed() || second.isClosed() {
			t.Fatal("login after save was refused")
		}
		if h, ok := srv.Player(id); !ok || mustCall(t, h, (*player.Player).Experience) != 100 {
			t.Fatal("login after save did not load the saved data")
		}
	})
}

// A client that never finishes spawning must not hold its connection and UUID,
// nor be told that it timed out if the Server closed.
func TestStalledSpawnTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, l, _ := newTestServer(t, Config{})
		stall := func() *testConn {
			conn := newTestConn(uuid.New())
			conn.stall = true
			l.conns <- conn
			synctest.Wait()
			return conn
		}

		first := stall()
		time.Sleep(startGameTimeout)
		synctest.Wait()
		if !first.isClosed() || first.reason != "Connection timeout." {
			t.Fatalf("stalled connection: closed = %v, reason = %q", first.isClosed(), first.reason)
		}
		if l.join(first.id).isClosed() {
			t.Fatal("UUID of the stalled connection was not released")
		}

		second := stall()
		_ = srv.Close()
		if want := chat.MessageServerDisconnect.Resolve(language.English); second.reason != want {
			t.Fatalf("connection stalled during shutdown: reason = %q, want %q", second.reason, want)
		}
	})
}

// Closing a player at any point while it spawns must close it exactly like one
// that did spawn, but Accept must not return it.
func TestCloseWhileSpawning(t *testing.T) {
	disconnect := func(p *player.Player) { p.Disconnect("no entry") }
	closeConn := func(p *player.Player) { p.Data().Session.CloseConnection() }
	panics := func(*player.Player) { panic(errHandlerPanic) }

	for name, test := range map[string]struct {
		onAdd, onJoinMessage func(p *player.Player)
		// messages is the number of join and quit messages expected.
		messages int
	}{
		"disconnect in HandleEntitySpawn":        {onAdd: disconnect},
		"connection closed in HandleEntitySpawn": {onAdd: closeConn},
		"panic in HandleEntitySpawn":             {onAdd: panics},
		"connection closed by join message":      {onJoinMessage: closeConn, messages: 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := chat.New()
				srv, l, prov := newTestServer(t, Config{Chat: c, JoinMessage: chat.MessageJoin, QuitMessage: chat.MessageQuit})
				viewer := l.join(uuid.New())
				time.Sleep(time.Second)

				id := uuid.New()
				var spawning *player.Player
				srv.World().Handle(spawnHandler{f: func(p *player.Player) {
					if spawning = p; test.onAdd != nil {
						test.onAdd(p)
					}
				}})
				messages := 0
				c.Subscribe(subscriber{f: func() {
					if messages++; test.onJoinMessage != nil {
						test.onJoinMessage(spawning)
					}
				}})
				conn := l.join(id)

				if _, online := srv.Player(id); online || !conn.isClosed() || srv.PlayerCount() != 1 {
					t.Fatal("player is still online")
				}
				if _, yielded := l.yielded.Load(id); yielded {
					t.Fatal("Accept returned a player that did not spawn")
				}
				if !prov.hasSaved(id) {
					t.Fatal("player data was not saved")
				}
				if messages != test.messages {
					t.Fatalf("%v join and quit messages were sent, want %v", messages, test.messages)
				}
				time.Sleep(time.Second)
				if added, removed := viewer.count(packet.IDAddPlayer), viewer.count(packet.IDRemoveActor); added != 1 || removed != 1 {
					t.Fatalf("viewer was sent %v AddPlayer and %v RemoveActor packets, want 1 of both", added, removed)
				}
			})
		})
	}
}

// Players whose world closed must not keep Server.Close waiting or their UUID
// reserved.
func TestPlayerInClosedWorld(t *testing.T) {
	newWorlds := func(readOnly bool) (source, destination *world.World) {
		destination = world.Config{Dim: world.End, Entities: entity.DefaultRegistry}.New()
		return world.Config{ReadOnly: readOnly, Entities: entity.DefaultRegistry, PortalDestination: func(world.Dimension) *world.World {
			return destination
		}}.New(), destination
	}

	t.Run("read-only world", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			srv, l, prov := newTestServer(t, Config{})
			w, destination := newWorlds(true)
			defer destination.Close()
			prov.w = w

			leaving, idle := l.join(uuid.New()), l.join(uuid.New())
			_ = w.Close()
			_ = leaving.Close()
			synctest.Wait()
			if _, online := srv.Player(leaving.id); online || srv.PlayerCount() != 1 {
				t.Fatal("player that left is still online")
			}
			_ = srv.Close()
			if !idle.isClosed() {
				t.Fatal("connection was not closed")
			}
		})
	})

	t.Run("both worlds during portal travel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			srv, l, prov := newTestServer(t, Config{})
			w, destination := newWorlds(false)
			prov.w = w

			conn := l.join(uuid.New())
			_ = destination.Close()
			h, _ := srv.Player(conn.id)
			player.Do(h, func(tx *world.Tx, p *player.Player) {
				// Deferred before the travel, so that the source refuses the player.
				tx.Defer(func(*world.Tx) {
					go w.Close()
					for w.Do(func(*world.Tx) {}).Err() == nil {
						time.Sleep(time.Millisecond)
					}
				})
				p.TravelThroughPortal(tx, world.End)
			})
			time.Sleep(time.Second)
			if !conn.isClosed() || srv.PlayerCount() != 0 || conn.count(packet.IDDisconnect) != 1 {
				t.Fatal("orphaned player was not disconnected")
			}
		})
	})
}

// A session that ends while its World closes must leave closing the player to
// the World, or to the one that the player is moved to, as those still save it.
// This runs in real time: synctest does not support waiting for World.Close.
func TestClosingWorldsSavePlayer(t *testing.T) {
	const settle = time.Second / 10

	srv, l, prov := newTestServer(t, Config{})
	source := world.Config{Entities: entity.DefaultRegistry}.New()
	gen := gatedGenerator{gate: make(chan struct{})}
	destination := world.Config{Entities: entity.DefaultRegistry, Generator: gen}.New()
	prov.w = source

	conn := newTestConn(uuid.New())
	l.conns <- conn
	for srv.PlayerCount() == 0 {
		time.Sleep(time.Millisecond)
	}

	var finishDestination func()
	source.Handle(closeHandler{f: func(tx *world.Tx) {
		h, _ := srv.Player(conn.id)
		e, _ := h.Entity(tx)
		tx.RemoveEntity(e)
		destination.Do(func(tx *world.Tx) { tx.AddEntity(h) })
		finishDestination = startClosing(destination)
	}})
	finishSource := startClosing(source)
	_ = conn.Close()
	time.Sleep(settle)

	// The source finishes closing while the player is being added to the
	// destination, which then has yet to close the player.
	finishSource()
	_ = source.Close()
	time.Sleep(settle)
	close(gen.gate)
	time.Sleep(settle)
	finishDestination()

	_ = srv.Close()
	if !prov.hasSaved(conn.id) {
		t.Fatal("player data was not saved")
	}
}

// startClosing closes w, but keeps it from closing its players until the
// function returned is called.
func startClosing(w *world.World) (finish func()) {
	release := make(chan struct{})
	w.Do(func(*world.Tx) { <-release })
	// World.Close first waits for tasks that did not fit in the queue.
	for range 1024 {
		w.Do(func(*world.Tx) {})
	}
	go w.Close()
	for w.Do(func(*world.Tx) {}).Err() == nil {
		time.Sleep(time.Millisecond)
	}
	return func() { close(release) }
}

// Connections may take seconds to close. Only Server.Close may wait for that.
func TestSlowConnectionClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, l, _ := newTestServer(t, Config{})
		conn := newTestConn(uuid.New())
		conn.closeDelay = 3 * time.Second
		l.conns <- conn
		synctest.Wait()

		start := time.Now()
		h, _ := srv.Player(conn.id)
		mustCall(t, h, func(p *player.Player) error { return p.Close() })
		if _, err := world.Call(t.Context(), srv.World(), func(*world.Tx) (struct{}, error) { return struct{}{}, nil }); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d != 0 {
			t.Fatalf("world was blocked for %v", d)
		}
		if _ = srv.Close(); time.Since(start) < conn.closeDelay {
			t.Fatal("server closed before the connection did")
		}
	})
}

// newTestServer starts a Server that accepts all players. It is closed at the
// end of the test, after which synctest reports any goroutine left behind.
func newTestServer(t *testing.T, conf Config) (*Server, *testListener, *testProvider) {
	l := &testListener{conns: make(chan *testConn), closed: make(chan struct{})}
	prov := &testProvider{saved: make(map[uuid.UUID]player.Config)}
	conf.Log = slog.New(slog.DiscardHandler)
	conf.Listeners = []func(Config) (Listener, error){func(Config) (Listener, error) { return l, nil }}
	conf.PlayerProvider = prov
	conf.DisableResourceBuilding = true

	srv := conf.New()
	srv.Listen()
	go func() {
		for running := true; running; {
			func() {
				// Handlers that panic while a player spawns do so through Accept.
				defer func() {
					r := recover()
					if running = r != nil; running && r != errHandlerPanic {
						panic(r)
					}
				}()
				for p := range srv.Accept() {
					l.yielded.Store(p.UUID(), true)
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, l, prov
}

// errHandlerPanic is the only value that handlers in tests may panic with.
var errHandlerPanic = errors.New("handler panicked")

func mustCall[T any](t *testing.T, h *world.EntityHandle, f func(p *player.Player) T) T {
	t.Helper()
	v, err := player.Call(t.Context(), h, func(_ *world.Tx, p *player.Player) (T, error) { return f(p), nil })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// testListener is a Listener that accepts the connections sent to conns.
type testListener struct {
	conns  chan *testConn
	closed chan struct{}
	// yielded holds the UUIDs of all players returned by Server.Accept.
	yielded sync.Map
}

// join connects a client and waits until it either spawned or was refused.
func (l *testListener) join(id uuid.UUID) *testConn {
	conn := newTestConn(id)
	l.conns <- conn
	synctest.Wait()
	return conn
}

func (l *testListener) Accept() (session.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *testListener) Disconnect(conn session.Conn, reason string) error {
	conn.(*testConn).reason = reason
	return conn.Close()
}

func (l *testListener) Close() error {
	close(l.closed)
	return nil
}

// testConn is a client that spawns, unless it stalls, and then sends nothing.
type testConn struct {
	id         uuid.UUID
	stall      bool
	closeDelay time.Duration

	once   sync.Once
	closed chan struct{}
	// reason is the message that the Listener disconnected the client with.
	reason string

	mu      sync.Mutex
	written map[uint32]int
}

func newTestConn(id uuid.UUID) *testConn {
	return &testConn{id: id, closed: make(chan struct{}), written: make(map[uint32]int)}
}

func (c *testConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

// count returns how many packets with the ID passed were written.
func (c *testConn) count(id uint32) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written[id]
}

func (c *testConn) StartGameContext(ctx context.Context, _ minecraft.GameData) error {
	if c.stall {
		<-ctx.Done()
	}
	return ctx.Err()
}

func (c *testConn) ReadPacket() (packet.Packet, error) {
	<-c.closed
	return nil, net.ErrClosed
}

func (c *testConn) WritePacket(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.written[pk.ID()]++
	return nil
}

func (c *testConn) Close() error {
	c.once.Do(func() {
		time.Sleep(c.closeDelay)
		close(c.closed)
	})
	return nil
}

func (c *testConn) IdentityData() login.IdentityData {
	return login.IdentityData{Identity: c.id.String(), DisplayName: c.id.String()}
}
func (c *testConn) ClientData() login.ClientData { return login.ClientData{} }
func (c *testConn) ClientCacheEnabled() bool     { return false }
func (c *testConn) ChunkRadius() int             { return 2 }
func (c *testConn) Latency() time.Duration       { return 0 }
func (c *testConn) Flush() error                 { return nil }
func (c *testConn) RemoteAddr() net.Addr         { return &net.UDPAddr{} }

// testProvider is a player.Provider that keeps data in memory. If gate is set,
// it blocks Load and Save until it is closed. If w is set, new players join it.
type testProvider struct {
	gate chan struct{}
	w    *world.World

	mu    sync.Mutex
	loads int
	saved map[uuid.UUID]player.Config
}

func (p *testProvider) loadCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loads
}

func (p *testProvider) hasSaved(id uuid.UUID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.saved[id]
	return ok
}

func (p *testProvider) Load(id uuid.UUID, dim func(world.Dimension) *world.World) (player.Config, *world.World, error) {
	p.mu.Lock()
	p.loads++
	conf, ok := p.saved[id]
	p.mu.Unlock()
	if p.gate != nil {
		<-p.gate
	}
	if p.w != nil {
		return conf, p.w, nil
	}
	if !ok {
		return conf, nil, errors.New("no data")
	}
	return conf, dim(world.Overworld), nil
}

func (p *testProvider) Save(id uuid.UUID, conf player.Config, _ *world.World) error {
	if p.gate != nil {
		<-p.gate
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saved[id] = conf
	return nil
}

func (p *testProvider) Close() error { return nil }

// spawnHandler calls f for every player added to a World.
type spawnHandler struct {
	world.NopHandler
	f func(p *player.Player)
}

func (h spawnHandler) HandleEntitySpawn(_ *world.Tx, e world.Entity) {
	if p, ok := e.(*player.Player); ok {
		h.f(p)
	}
}

// closeHandler calls f when a World closes, before it closes its players.
type closeHandler struct {
	world.NopHandler
	f func(tx *world.Tx)
}

func (h closeHandler) HandleClose(tx *world.Tx) { h.f(tx) }

// gatedGenerator generates empty chunks once gate is closed.
type gatedGenerator struct {
	world.NopGenerator
	gate chan struct{}
}

func (g gatedGenerator) GenerateChunk(world.ChunkPos, *chunk.Chunk) { <-g.gate }

// subscriber is a chat.Subscriber that calls f for every message.
type subscriber struct{ f func() }

func (s subscriber) Message(...any)  { s.f() }
func (s subscriber) UUID() uuid.UUID { return uuid.UUID{1} }
