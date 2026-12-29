package session

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func nextBossPacket[T packet.Packet](t *testing.T, s *Session) T {
	t.Helper()
	select {
	case pk := <-s.packets:
		v, ok := pk.(T)
		if !ok {
			t.Fatalf("got %T, want %T", pk, v)
		}
		return v
	default:
		t.Fatal("missing boss bar packet")
		panic("unreachable")
	}
}

func expectBossEvent(t *testing.T, s *Session, id int64, event uint8) *packet.BossEvent {
	t.Helper()
	pk := nextBossPacket[*packet.BossEvent](t, s)
	if pk.BossEntityUniqueID != id || pk.EventType != event {
		t.Fatalf("got %+v, want ID %d event %d", pk, id, event)
	}
	return pk
}

func expectNamedBossBar(t *testing.T, s *Session, id int64) *packet.BossEvent {
	t.Helper()
	actor := nextBossPacket[*packet.AddActor](t, s)
	if actor.EntityUniqueID != id || actor.EntityRuntimeID != uint64(id) || actor.EntityType == "" ||
		!protocol.EntityMetadata(actor.EntityMetadata).Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagInvisible) {
		t.Fatalf("expected invisible actor %d, got %+v", id, actor)
	}
	return expectBossEvent(t, s, id, packet.BossEventShow)
}

func expectNamedBossRemoval(t *testing.T, s *Session, id int64) {
	t.Helper()
	expectBossEvent(t, s, id, packet.BossEventHide)
	if got := nextBossPacket[*packet.RemoveActor](t, s).EntityUniqueID; got != id {
		t.Fatalf("removed actor %d, want %d", got, id)
	}
}

func TestBossBarUpdates(t *testing.T) {
	s := &Session{packets: make(chan packet.Packet, 64), currentEntityRuntimeID: 41}
	s.ShowBossBar("a", "First", 1, 1)
	s.ShowBossBar("b", "Second", 2, 0.5)
	expectNamedBossBar(t, s, 42)
	expectNamedBossBar(t, s, 43)

	s.ShowBossBar("a", "Updated", 3, 0.25)
	s.ShowBossBar("a", "Updated", 3, 0.25)
	if expectBossEvent(t, s, 42, packet.BossEventTitle).BossBarTitle != "Updated" ||
		expectBossEvent(t, s, 42, packet.BossEventHealthPercentage).HealthPercentage != 0.25 ||
		expectBossEvent(t, s, 42, packet.BossEventTexture).Colour != 3 {
		t.Fatal("incorrect boss bar update")
	}
	s.HideBossBar("missing")
	s.HideBossBar("b")
	s.HideBossBar("b")
	expectNamedBossRemoval(t, s, 43)
	s.reshowBossBars()
	bar := expectNamedBossBar(t, s, 42)
	if bar.BossBarTitle != "Updated" || bar.HealthPercentage != 0.25 || bar.Colour != 3 || len(s.packets) != 0 || s.currentEntityRuntimeID != 43 {
		t.Fatalf("unexpected state after reshow: %+v, %d extra packets, last ID %d", bar, len(s.packets), s.currentEntityRuntimeID)
	}
}

func TestBossBarDefaultAndClear(t *testing.T) {
	s := &Session{packets: make(chan packet.Packet, 64), currentEntityRuntimeID: selfEntityRuntimeID}
	s.ShowBossBar("", "Empty name", 1, 1)
	s.SendBossBar("Default", 2, 1)
	s.SendBossBar("Default", 2, 0.5)
	s.RemoveBossBar()
	s.RemoveBossBar()
	expectNamedBossBar(t, s, 2)
	expectBossEvent(t, s, selfEntityRuntimeID, packet.BossEventShow)
	expectBossEvent(t, s, selfEntityRuntimeID, packet.BossEventHealthPercentage)
	expectBossEvent(t, s, selfEntityRuntimeID, packet.BossEventHide)

	s.SendBossBar("Default", 2, 1)
	s.ShowBossBar("other", "Other", 3, 1)
	expectBossEvent(t, s, selfEntityRuntimeID, packet.BossEventShow)
	expectNamedBossBar(t, s, 3)
	s.ClearBossBars()
	s.ClearBossBars()
	s.reshowBossBars()
	expectNamedBossRemoval(t, s, 2)
	expectBossEvent(t, s, selfEntityRuntimeID, packet.BossEventHide)
	expectNamedBossRemoval(t, s, 3)
	if len(s.packets) != 0 {
		t.Fatalf("got %d extra packets", len(s.packets))
	}
}

func TestBossBarNop(t *testing.T) {
	Nop.ShowBossBar("a", "Named", 1, 1)
	Nop.SendBossBar("Default", 2, 1)
	Nop.reshowBossBars()
	if len(Nop.bossBars) != 0 || Nop.currentEntityRuntimeID != 0 {
		t.Fatal("Nop retained boss bar state")
	}
	Nop.HideBossBar("a")
	Nop.RemoveBossBar()
	Nop.ClearBossBars()
}
