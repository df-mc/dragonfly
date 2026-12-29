package session

import (
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type bossBar struct {
	name      string
	runtimeID uint64
	title     string
	colour    uint8
	health    float32
}

// SendBossBar shows or updates the default boss bar, leaving named bars alone.
func (s *Session) SendBossBar(text string, colour uint8, healthPercentage float64) {
	s.showBossBar("", true, text, colour, healthPercentage)
}

// ShowBossBar shows a named boss bar or updates it in place.
func (s *Session) ShowBossBar(id string, text string, colour uint8, healthPercentage float64) {
	s.showBossBar(id, false, text, colour, healthPercentage)
}

// bossBarIndex distinguishes the default bar from a named bar with an empty ID.
// The caller must hold bossBarsMu.
func (s *Session) bossBarIndex(name string, defaultBar bool) int {
	for i, bar := range s.bossBars {
		if bar.name == name && (bar.runtimeID == selfEntityRuntimeID) == defaultBar {
			return i
		}
	}
	return -1
}

func (s *Session) showBossBar(name string, defaultBar bool, text string, colour uint8, healthPercentage float64) {
	if s == Nop {
		return
	}
	s.bossBarsMu.Lock()
	defer s.bossBarsMu.Unlock()

	bar := bossBar{name: name, title: text, colour: colour, health: float32(healthPercentage)}
	if i := s.bossBarIndex(name, defaultBar); i >= 0 {
		old := s.bossBars[i]
		bar.runtimeID = old.runtimeID
		s.bossBars[i] = bar
		if old.title != bar.title {
			s.sendBossEvent(bar, packet.BossEventTitle)
		}
		if old.health != bar.health {
			s.sendBossEvent(bar, packet.BossEventHealthPercentage)
		}
		if old.colour != bar.colour {
			s.sendBossEvent(bar, packet.BossEventTexture)
		}
		return
	}

	bar.runtimeID = selfEntityRuntimeID
	if !defaultBar {
		// Reserve an ID alongside world entities, without registering a world handle.
		s.entityMutex.Lock()
		s.currentEntityRuntimeID = max(s.currentEntityRuntimeID, selfEntityRuntimeID) + 1
		bar.runtimeID = s.currentEntityRuntimeID
		s.entityMutex.Unlock()
	}
	s.bossBars = append(s.bossBars, bar)
	s.spawnBossBar(bar)
}

// reshowBossBars restores bars in display order after the client discards its actors.
func (s *Session) reshowBossBars() {
	if s == Nop {
		return
	}
	s.bossBarsMu.Lock()
	defer s.bossBarsMu.Unlock()
	for _, bar := range s.bossBars {
		s.spawnBossBar(bar)
	}
}

func (s *Session) spawnBossBar(bar bossBar) {
	if bar.runtimeID != selfEntityRuntimeID {
		metadata := protocol.NewEntityMetadata()
		metadata.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagInvisible)
		metadata.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagSilent)
		metadata[protocol.EntityDataKeyScale] = float32(0)
		metadata[protocol.EntityDataKeyWidth] = float32(0)
		metadata[protocol.EntityDataKeyHeight] = float32(0)
		s.writePacket(&packet.AddActor{
			EntityUniqueID:  int64(bar.runtimeID),
			EntityRuntimeID: bar.runtimeID,
			EntityType:      "minecraft:creeper",
			Position:        mgl32.Vec3{0, -128, 0},
			EntityMetadata:  metadata,
		})
	}
	s.sendBossEvent(bar, packet.BossEventShow)
}

func (s *Session) sendBossEvent(bar bossBar, event uint8) {
	s.writePacket(&packet.BossEvent{
		BossEntityUniqueID: int64(bar.runtimeID),
		EventType:          event,
		BossBarTitle:       bar.title,
		HealthPercentage:   bar.health,
		Colour:             bar.colour,
	})
}

// RemoveBossBar removes only the default boss bar.
func (s *Session) RemoveBossBar() {
	s.hideBossBar("", true)
}

// HideBossBar removes the named boss bar if it is visible.
func (s *Session) HideBossBar(id string) {
	s.hideBossBar(id, false)
}

func (s *Session) hideBossBar(name string, defaultBar bool) {
	if s == Nop {
		return
	}
	s.bossBarsMu.Lock()
	defer s.bossBarsMu.Unlock()
	if i := s.bossBarIndex(name, defaultBar); i >= 0 {
		s.despawnBossBar(s.bossBars[i])
		s.bossBars = slices.Delete(s.bossBars, i, i+1)
	}
}

// ClearBossBars removes the default boss bar and all named boss bars.
func (s *Session) ClearBossBars() {
	if s == Nop {
		return
	}
	s.bossBarsMu.Lock()
	defer s.bossBarsMu.Unlock()
	for _, bar := range s.bossBars {
		s.despawnBossBar(bar)
	}
	s.bossBars = nil
}

func (s *Session) despawnBossBar(bar bossBar) {
	s.sendBossEvent(bar, packet.BossEventHide)
	if bar.runtimeID != selfEntityRuntimeID {
		s.writePacket(&packet.RemoveActor{EntityUniqueID: int64(bar.runtimeID)})
	}
}
