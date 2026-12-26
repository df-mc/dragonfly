package player

import (
	"net"
	"testing"

	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestListedPlayerSkin verifies that viewing a listed player only sends their
// skin if it changed after they joined, even if the viewer did not see it change.
func TestListedPlayerSkin(t *testing.T) {
	w := world.Config{Synchronous: true}.New()
	defer w.Close()

	list := session.NewList()
	join := func() (*testConn, *session.Session, *world.EntityHandle) {
		conn := &testConn{packets: make(chan packet.Packet, 64)}
		s := session.Config{List: list}.New(conn)
		t.Cleanup(s.CloseConnection)

		conf := Config{UUID: uuid.New(), Skin: skin.New(64, 64), Session: s}
		h := world.EntitySpawnOpts{ID: conf.UUID}.New(Type, conf)
		s.SetHandle(h, conf.Skin)
		return conn, s, h
	}
	_, _, h := join()
	_, _, copied := join()
	conn, viewer, _ := join()

	err := w.Do(func(tx *world.Tx) {
		p := tx.AddEntity(h).(*Player)
		defer tx.RemoveEntity(p)

		viewer.ViewEntity(p)
		if n := len(conn.skins(viewer)); n != 0 {
			t.Fatalf("expected no skin to be sent for an unchanged skin, got %v", n)
		}

		changed := skin.New(64, 64)
		changed.Pix[0] = 0xff
		p.SetSkin(changed)
		if n := len(conn.skins(viewer)); n != 0 {
			t.Fatalf("expected skin change to be out of view, got %v", n)
		}

		lateConn, late, _ := join()
		for conn, viewer := range map[*testConn]*session.Session{conn: viewer, lateConn: late} {
			viewer.ViewEntity(p)
			if skins := conn.skins(viewer); len(skins) != 1 || skins[0].Skin.SkinData[0] != 0xff {
				t.Fatalf("expected the changed skin to be sent once, got %v", len(skins))
			}
		}

		// An NPC with the UUID of a listed player replaces the skin of that player.
		npc := world.EntitySpawnOpts{ID: copied.UUID()}.New(Type, Config{UUID: copied.UUID(), Skin: changed})
		for _, h := range []*world.EntityHandle{npc, copied} {
			p := tx.AddEntity(h).(*Player)
			defer tx.RemoveEntity(p)

			viewer.ViewEntity(p)
			if skins := conn.skins(viewer); len(skins) != 1 || skins[0].Skin.SkinData[0] != p.Skin().Pix[0] {
				t.Fatalf("expected the skin of an entity with a shared UUID to be sent once, got %v", len(skins))
			}
		}
	}).Err()
	if err != nil {
		t.Fatal(err)
	}
}

// testConn is a session.Conn that records the packets written to it.
type testConn struct {
	session.Conn
	packets chan packet.Packet
}

func (*testConn) Close() error                     { return nil }
func (*testConn) IdentityData() login.IdentityData { return login.IdentityData{} }
func (*testConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (*testConn) ChunkRadius() int                 { return 0 }
func (c *testConn) WritePacket(pk packet.Packet) error {
	c.packets <- pk
	return nil
}

// skins returns all skin packets sent to s since the last call.
func (c *testConn) skins(s *session.Session) (skins []*packet.PlayerSkin) {
	s.ViewTime(0)
	for pk := range c.packets {
		switch pk := pk.(type) {
		case *packet.PlayerSkin:
			skins = append(skins, pk)
		case *packet.SetTime:
			return skins
		}
	}
	return nil
}
