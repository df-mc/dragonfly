package session

import (
	"time"

	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/player/scoreboard"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/text/language"
)

// SendMessage ...
func (s *Session) SendMessage(message string) {
	s.writePacket(&packet.Text{
		TextType: packet.TextTypeRaw,
		Message:  message,
	})
}

// SendTranslation sends a translation localised for a specific language.Tag.
func (s *Session) SendTranslation(t chat.Translation, l language.Tag, a []any) {
	tr := t.F(a...)
	s.writePacket(&packet.Text{
		TextType:         packet.TextTypeTranslation,
		NeedsTranslation: true,
		Message:          tr.Resolve(l),
		Parameters:       tr.Params(l),
	})
}

// SendTip ...
func (s *Session) SendTip(message string) {
	s.writePacket(&packet.Text{
		TextType: packet.TextTypeTip,
		Message:  message,
	})
}

// SendAnnouncement ...
func (s *Session) SendAnnouncement(message string) {
	s.writePacket(&packet.Text{
		TextType: packet.TextTypeAnnouncement,
		Message:  message,
	})
}

// SendPopup ...
func (s *Session) SendPopup(message string) {
	s.writePacket(&packet.Text{
		TextType: packet.TextTypePopup,
		Message:  message,
	})
}

// SendJukeboxPopup ...
func (s *Session) SendJukeboxPopup(message string) {
	s.writePacket(&packet.Text{
		TextType: packet.TextTypeJukeboxPopup,
		Message:  message,
	})
}

// SendToast ...
func (s *Session) SendToast(title, message string) {
	s.writePacket(&packet.ToastRequest{
		Title:   title,
		Message: message,
	})
}

// scoreboardState holds the objective and displayed lines last queued for the client.
type scoreboardState struct {
	name       string
	descending bool
	lines      []string
}

// SendScoreboard displays sb, updating only the lines that changed.
func (s *Session) SendScoreboard(sb *scoreboard.Scoreboard) {
	if s == Nop {
		return
	}
	name, descending, lines := sb.Name(), sb.Descending(), sb.Lines()
	// Lines returns a private copy in display order. Compare the actual names sent
	// to the client, including the distinct colour codes used for blank lines.
	for i, line := range lines {
		if line == "" {
			lines[i] = "§" + colours[i]
		}
	}

	// Keep the diff and its packets ordered with other sends and removals.
	s.scoreboardMu.Lock()
	defer s.scoreboardMu.Unlock()

	var remove, add []protocol.ScoreboardEntry
	if s.scoreboard == nil || s.scoreboard.name != name || s.scoreboard.descending != descending {
		if s.scoreboard != nil {
			s.writePacket(&packet.RemoveObjective{ObjectiveName: s.scoreboard.name})
		}
		pk := &packet.SetDisplayObjective{
			DisplaySlot:   packet.ScoreboardSlotSidebar,
			ObjectiveName: name,
			DisplayName:   name,
			CriteriaName:  "dummy",
			SortOrder:     packet.ScoreboardSortOrderAscending,
		}
		if descending {
			pk.SortOrder = packet.ScoreboardSortOrderDescending
		}
		s.writePacket(pk)
		s.scoreboard = &scoreboardState{name: name, descending: descending}
		add = make([]protocol.ScoreboardEntry, 0, len(lines))
	}

	previous := s.scoreboard.lines
	for i := range max(len(previous), len(lines)) {
		if i < len(previous) && i < len(lines) && previous[i] == lines[i] {
			continue
		}
		entry := protocol.ScoreboardEntry{EntryID: int64(i), ObjectiveName: name, Score: int32(i)}
		if i < len(previous) {
			entry.IdentityType = protocol.ScoreboardIdentityRemove
			remove = append(remove, entry)
		}
		if i < len(lines) {
			entry.IdentityType = protocol.ScoreboardIdentityFakePlayer
			entry.DisplayName = lines[i]
			add = append(add, entry)
		}
	}
	// The client needs the old entries removed before their IDs can be reused.
	if len(remove) > 0 {
		s.writePacket(&packet.SetScore{Entries: remove})
	}
	if len(add) > 0 {
		s.writePacket(&packet.SetScore{Entries: add})
	}
	s.scoreboard.lines = lines
}

// colours holds a list of colour codes to be filled out for empty lines in a scoreboard.
var colours = [15]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "a", "b", "c", "d", "e", "f"}

// RemoveScoreboard removes the scoreboard currently displayed, if any.
func (s *Session) RemoveScoreboard() {
	s.scoreboardMu.Lock()
	defer s.scoreboardMu.Unlock()
	if s.scoreboard != nil {
		s.writePacket(&packet.RemoveObjective{ObjectiveName: s.scoreboard.name})
		s.scoreboard = nil
	}
}

// SendBossBar sends a boss bar to the player with the text passed and the health percentage of the bar.
// SendBossBar removes any boss bar that might be active before sending the new one.
func (s *Session) SendBossBar(text string, colour uint8, healthPercentage float64) {
	s.RemoveBossBar()
	s.writePacket(&packet.BossEvent{
		BossEntityUniqueID: selfEntityRuntimeID,
		EventType:          packet.BossEventShow,
		BossBarTitle:       text,
		HealthPercentage:   float32(healthPercentage),
		Colour:             colour,
	})
}

// RemoveBossBar removes any boss bar currently active on the player's screen.
func (s *Session) RemoveBossBar() {
	s.writePacket(&packet.BossEvent{
		BossEntityUniqueID: selfEntityRuntimeID,
		EventType:          packet.BossEventHide,
	})
}

const tickLength = time.Second / 20

// SetTitleDurations ...
func (s *Session) SetTitleDurations(fadeInDuration, remainDuration, fadeOutDuration time.Duration) {
	s.writePacket(&packet.SetTitle{
		ActionType:      packet.TitleActionSetDurations,
		FadeInDuration:  int32(fadeInDuration / tickLength),
		RemainDuration:  int32(remainDuration / tickLength),
		FadeOutDuration: int32(fadeOutDuration / tickLength),
	})
}

// SendTitle ...
func (s *Session) SendTitle(text string) {
	s.writePacket(&packet.SetTitle{ActionType: packet.TitleActionSetTitle, Text: text})
}

// SendSubtitle ...
func (s *Session) SendSubtitle(text string) {
	s.writePacket(&packet.SetTitle{ActionType: packet.TitleActionSetSubtitle, Text: text})
}

// SendActionBarMessage ...
func (s *Session) SendActionBarMessage(text string) {
	s.writePacket(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: text})
}
