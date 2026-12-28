package session

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"
	"testing/synctest"

	"github.com/df-mc/dragonfly/server/player/scoreboard"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func newScoreboardSession() *Session {
	return &Session{packets: make(chan packet.Packet, 16), closeBackground: make(chan struct{})}
}

func checkScoreboardPackets(t *testing.T, s *Session, want ...packet.Packet) {
	t.Helper()
	if len(s.packets) != len(want) {
		t.Fatalf("got %d packets, want %d", len(s.packets), len(want))
	}
	for i, expected := range want {
		if got := <-s.packets; !reflect.DeepEqual(got, expected) {
			t.Fatalf("packet %d: got %+v, want %+v", i, got, expected)
		}
	}
}

func displayObjective(name string, order int32) *packet.SetDisplayObjective {
	return &packet.SetDisplayObjective{DisplaySlot: "sidebar", ObjectiveName: name, DisplayName: name, CriteriaName: "dummy", SortOrder: order}
}

// An empty string denotes a removal. Displayed blank lines have padding or a colour code.
func scores(name string, start int, lines ...string) *packet.SetScore {
	pk := &packet.SetScore{}
	for i, line := range lines {
		e := protocol.ScoreboardEntry{
			EntryID: int64(start + i), Score: int32(start + i), ObjectiveName: name,
			IdentityType: protocol.ScoreboardIdentityFakePlayer, DisplayName: line,
		}
		if line == "" {
			e.IdentityType = protocol.ScoreboardIdentityRemove
		}
		pk.Entries = append(pk.Entries, e)
	}
	return pk
}

func TestScoreboardResend(t *testing.T) {
	s := newScoreboardSession()
	sb := scoreboard.New("Test")
	sb.Set(0, "a")
	sb.Set(2, "c")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, displayObjective("Test", packet.ScoreboardSortOrderAscending), scores("Test", 0, " a ", "   ", " c "))
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s)
	sb.Set(1, "b")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("Test", 1, ""), scores("Test", 1, " b "))
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s)
	sb.RemovePadding()
	sb.Set(4, "e")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("Test", 0, "", "", ""), scores("Test", 0, "a", "b", "c", "§4", "e"))
	if sb.Lines()[3] != "" {
		t.Fatal("blank line changed in caller's scoreboard")
	}
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s)
	sb.Remove(3)
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("Test", 3, "", ""), scores("Test", 3, "e"))
	sb.Remove(3)
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("Test", 3, ""))
	sb.Set(3, "e")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("Test", 3, "e"))
}

func TestScoreboardObjective(t *testing.T) {
	s := newScoreboardSession()
	sb := scoreboard.New("A")
	sb.Set(0, "x")
	sb.Set(1, "y")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, displayObjective("A", packet.ScoreboardSortOrderAscending), scores("A", 0, " x ", " y "))
	sb.SetDescending()
	s.SendScoreboard(sb)
	display := displayObjective("A", packet.ScoreboardSortOrderDescending)
	checkScoreboardPackets(t, s, &packet.RemoveObjective{ObjectiveName: "A"}, display, scores("A", 0, " y ", " x "))
	sb.Set(0, "z")
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, scores("A", 1, ""), scores("A", 1, " z "))
	sb = scoreboard.New("B")
	sb.Set(0, "y")
	s.SendScoreboard(sb)
	display = displayObjective("B", packet.ScoreboardSortOrderAscending)
	checkScoreboardPackets(t, s, &packet.RemoveObjective{ObjectiveName: "A"}, display, scores("B", 0, " y "))
	s.RemoveScoreboard()
	checkScoreboardPackets(t, s, &packet.RemoveObjective{ObjectiveName: "B"})
	s.RemoveScoreboard()
	checkScoreboardPackets(t, s)
	s.SendScoreboard(sb)
	checkScoreboardPackets(t, s, display, scores("B", 0, " y "))
}

func TestScoreboardConcurrentRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newScoreboardSession()
		sb := scoreboard.New("A")
		sb.Set(0, "x")
		s.SendScoreboard(sb)
		// Block a replacement on its first packet before requesting removal.
		s.packets = make(chan packet.Packet)
		sb.Set(0, "y")
		go s.SendScoreboard(sb)
		synctest.Wait()
		go s.RemoveScoreboard()
		for _, want := range []packet.Packet{scores("A", 0, ""), scores("A", 0, " y "), &packet.RemoveObjective{ObjectiveName: "A"}} {
			if got := <-s.packets; !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		}
	})
}

func TestScoreboardFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newScoreboardSession()
		sb := scoreboard.New("A")
		sb.Set(0, "x")
		s.SendScoreboard(sb)
		for len(s.packets) < cap(s.packets) {
			s.ViewTime(100)
		}
		s.SendScoreboard(sb) // Must return even with no writer.
		sb.Set(0, "y")
		done := make(chan struct{})
		go func() {
			s.SendScoreboard(sb)
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("changed line dropped on a full queue")
		default:
		}
		close(s.closeBackground)
		<-done
	})
}

func BenchmarkScoreboardResend(b *testing.B) {
	for _, change := range []bool{false, true} {
		b.Run(fmt.Sprintf("oneChanged=%t", change), func(b *testing.B) {
			s := newScoreboardSession()
			sb := scoreboard.New("Dragonfly")
			for i := range 15 {
				sb.Set(i, fmt.Sprintf("Player %02d: 100", i))
			}
			s.SendScoreboard(sb)
			for len(s.packets) > 0 {
				<-s.packets
			}
			var buf bytes.Buffer
			w := protocol.NewWriter(&buf, 0)
			edits := [2]string{"Player 02: 101", "Player 02: 100"}
			var i, packets, entries, size int
			b.ReportAllocs()
			for b.Loop() {
				if change {
					sb.Set(2, edits[i%2])
					i++
				}
				s.SendScoreboard(sb)
				for len(s.packets) > 0 {
					pk := <-s.packets
					buf.Reset()
					h := packet.Header{PacketID: pk.ID()}
					_ = h.Write(&buf)
					pk.Marshal(w)
					packets++
					entries += len(pk.(*packet.SetScore).Entries)
					size += buf.Len()
				}
			}
			b.ReportMetric(float64(packets)/float64(b.N), "packets/update")
			b.ReportMetric(float64(entries)/float64(b.N), "entries/update")
			b.ReportMetric(float64(size)/float64(b.N), "rawB/update")
		})
	}
}
