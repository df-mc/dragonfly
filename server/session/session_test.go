package session_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestPacketBatchSize verifies that queued packets share transactions in order, up to the limit. Time does not pass
// during the test, so any delay to wait for more packets would leave them unhandled.
func TestPacketBatchSize(t *testing.T) {
	for _, test := range []struct {
		packets int
		want    []int
	}{{1, []int{1}}, {4, []int{4}}, {16, []int{16}}, {17, []int{16, 1}}} {
		t.Run(strconv.Itoa(test.packets), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newTestSession(t)
				var messages []string
				for i := range test.packets {
					messages = append(messages, strconv.Itoa(i))
				}
				release := s.block()
				s.send(messages...)
				synctest.Wait()
				release()
				s.expect(t, messages, test.want)
			})
		})
	}
}

// TestPacketBatchStop verifies that packets following one with an effect that ends the batch are handled in a new
// transaction, or not at all if the session was closed.
func TestPacketBatchStop(t *testing.T) {
	all := []string{"a", "b", "c", "d"}

	for name, test := range map[string]struct {
		// stop is called when handling message "b". end is called after sending all messages.
		stop   func(s *testSession, ctx *player.Context)
		end    func(s *testSession)
		want   []string
		txs    []int
		closed bool
		log    string
	}{
		"deferred": {
			stop: func(s *testSession, ctx *player.Context) {
				ctx.Defer(func(ctx *player.Context) { s.record("deferred", ctx.Tx) })
			},
			want: []string{"a", "b", "deferred", "c", "d"}, txs: []int{2, 1, 2},
		},
		"other world": {
			stop: func(s *testSession, ctx *player.Context) {
				ctx.Cancel()
				h := ctx.RemoveEntity(ctx.Player())
				s.other.Do(func(tx *world.Tx) {
					s.record("moved", tx)
					tx.AddEntity(h)
				})
			},
			want: []string{"a", "b", "moved", "c", "d"}, txs: []int{2, 1, 2},
		},
		"same world": {
			stop: func(_ *testSession, ctx *player.Context) {
				ctx.Cancel()
				ctx.AddEntity(ctx.RemoveEntity(ctx.Player()))
			},
			want: all, txs: []int{2, 2},
		},
		"player disconnected": {
			stop: func(_ *testSession, ctx *player.Context) {
				ctx.Cancel()
				ctx.Player().Disconnect()
			},
			want: all[:2], txs: []int{2}, closed: true,
		},
		"session closed directly": {
			stop: func(s *testSession, ctx *player.Context) {
				ctx.Cancel()
				s.Close(ctx.Tx, ctx.Player())
			},
			want: all[:2], txs: []int{2}, closed: false,
		},
		"connection closed": {
			stop: func(s *testSession, _ *player.Context) { s.CloseConnection() },
			want: all[:2], txs: []int{2}, closed: true,
		},
		"connection closed while queued": {
			end:  func(s *testSession) { s.CloseConnection() },
			want: nil, txs: nil, closed: true,
		},
		"handler error": {
			end: func(s *testSession) {
				s.conn.packets <- &packet.Text{TextType: packet.TextTypeRaw}
				s.send("unhandled")
			},
			want: all, txs: []int{4}, closed: true, log: "process packet: *packet.Text: TextType should always be Chat",
		},
		"end of connection": {
			end:  func(s *testSession) { close(s.conn.packets) },
			want: all, txs: []int{4}, closed: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newTestSession(t)
				s.onChat = func(ctx *player.Context, message string) {
					if message == "b" && test.stop != nil {
						test.stop(s, ctx)
					}
				}
				release := s.block()
				s.send(all...)
				if test.end != nil {
					test.end(s)
				}
				synctest.Wait()
				release()
				s.expect(t, test.want, test.txs)
				if closed := s.quits == 1; closed != test.closed {
					t.Fatalf("player quit = %v, want %v", closed, test.closed)
				}
				if !strings.Contains(s.log.String(), test.log) {
					t.Fatalf("log = %q, want it to contain %q", s.log.String(), test.log)
				}
			})
		})
	}
}

// TestDisconnectWithFullQueue verifies that a player disconnected while more packets arrive than fit in the queue is
// closed once, without handling those packets or leaving goroutines behind.
func TestDisconnectWithFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestSession(t)
		release := s.block()
		s.Do(func(_ *world.Tx, p *player.Player) { p.Disconnect() })
		synctest.Wait()
		go func() {
			for s.send("unhandled") {
			}
		}()
		synctest.Wait()
		release()
		s.expect(t, nil, nil)
		if s.quits != 1 {
			t.Fatalf("player quit %d times, want 1", s.quits)
		}
	})
}

// testSession is a player with a session that records the messages it handles.
type testSession struct {
	player.NopHandler
	player.Ref
	*session.Session

	conn     *testConn
	w, other *world.World
	log      bytes.Buffer
	onChat   func(ctx *player.Context, message string)

	mu     sync.Mutex
	events []string
	txs    []*world.Tx
	quits  int
}

// newTestSession spawns a player with a session in a new world. It must be called in a synctest bubble, which fails
// the test if any goroutine of the session outlives it.
func newTestSession(t *testing.T) *testSession {
	s := &testSession{conn: &testConn{packets: make(chan packet.Packet), closed: make(chan struct{})}}
	log := slog.New(slog.NewTextHandler(&s.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.w, s.other = world.Config{}.New(), world.Config{}.New()

	s.Session = session.Config{
		Log: log, MaxChunkRadius: 1, Chat: chat.New(), List: &session.List{},
		HandleStop: func(*world.Tx, session.Controllable) {},
	}.New(s.conn)
	conf := player.Config{Name: testName, UUID: uuid.New(), Session: s.Session}
	h := world.EntitySpawnOpts{ID: conf.UUID}.New(player.Type, conf)
	s.SetHandle(h, skin.Skin{})
	s.Ref = player.NewRef(h)
	if err := s.w.Do(func(tx *world.Tx) {
		p := tx.AddEntity(h).(*player.Player)
		p.Handle(s)
		s.Spawn(p, tx)
	}).Wait(context.Background()); err != nil {
		t.Fatalf("spawn player: %v", err)
	}
	synctest.Wait()

	t.Cleanup(func() {
		_ = s.w.Close()
		_ = s.other.Close()
	})
	return s
}

// block occupies the world until the function returned is called.
func (s *testSession) block() (release func()) {
	c := make(chan struct{})
	s.w.Do(func(*world.Tx) { <-c })
	return func() { close(c) }
}

// send sends chat messages from the client, returning false if the connection was closed.
func (s *testSession) send(messages ...string) bool {
	for _, message := range messages {
		select {
		case s.conn.packets <- &packet.Text{TextType: packet.TextTypeChat, SourceName: testName, Message: message}:
		case <-s.conn.closed:
			return false
		}
	}
	return true
}

// expect waits for the session to be idle and verifies the events recorded and the number of events in each
// consecutive transaction.
func (s *testSession) expect(t *testing.T, events []string, txs []int) {
	t.Helper()
	synctest.Wait()
	if !slices.Equal(s.events, events) {
		t.Fatalf("events = %v, want %v", s.events, events)
	}
	var got []int
	for i, tx := range s.txs {
		if i == 0 || tx != s.txs[i-1] {
			got = append(got, 0)
		}
		got[len(got)-1]++
	}
	if !slices.Equal(got, txs) {
		t.Fatalf("events per transaction = %v, want %v", got, txs)
	}
}

func (s *testSession) record(event string, tx *world.Tx) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events, s.txs = append(s.events, event), append(s.txs, tx)
}

func (s *testSession) HandleChat(ctx *player.Context, message *string) {
	s.record(*message, ctx.Tx)
	if s.onChat != nil {
		s.onChat(ctx, *message)
	}
}

func (s *testSession) HandleQuit(*player.Player) { s.quits++ }

const testName = "Test"

// testConn is a session.Conn that reads packets from a channel and discards packets written to it.
type testConn struct {
	packets chan packet.Packet
	closed  chan struct{}
	once    sync.Once
}

func (c *testConn) ReadPacket() (packet.Packet, error) {
	select {
	case pk, ok := <-c.packets:
		if !ok {
			return nil, io.EOF
		}
		return pk, nil
	case <-c.closed:
		return nil, net.ErrClosed
	}
}

func (c *testConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *testConn) IdentityData() login.IdentityData {
	return login.IdentityData{DisplayName: testName}
}
func (c *testConn) ClientData() login.ClientData                               { return login.ClientData{} }
func (c *testConn) ClientCacheEnabled() bool                                   { return false }
func (c *testConn) ChunkRadius() int                                           { return 1 }
func (c *testConn) Latency() time.Duration                                     { return 0 }
func (c *testConn) Flush() error                                               { return nil }
func (c *testConn) RemoteAddr() net.Addr                                       { return &net.UDPAddr{} }
func (c *testConn) WritePacket(packet.Packet) error                            { return nil }
func (c *testConn) StartGameContext(context.Context, minecraft.GameData) error { return nil }
