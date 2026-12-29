package session

import (
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type teleportActor struct {
	world.Entity
	handle *world.EntityHandle
}

func (a teleportActor) H() *world.EntityHandle  { return a.handle }
func (a teleportActor) Rotation() cube.Rotation { return cube.Rotation{120, -25} }

type teleportPlayer struct {
	Controllable
	actor teleportActor
}

func (p teleportPlayer) H() *world.EntityHandle  { return p.actor.H() }
func (p teleportPlayer) Rotation() cube.Rotation { return p.actor.Rotation() }

func TestViewEntityTeleportRotation(t *testing.T) {
	a := teleportActor{handle: &world.EntityHandle{}}
	s := &Session{
		entityRuntimeIDs: map[*world.EntityHandle]uint64{a.handle: selfEntityRuntimeID},
		packets:          make(chan packet.Packet, 4),
	}
	pos := mgl64.Vec3{3, 64, 7}
	s.ViewEntityTeleport(teleportPlayer{actor: a}, pos)
	s.entityRuntimeIDs[a.handle] = 2
	s.ViewEntityTeleport(a, pos)
	close(s.packets)

	<-s.packets // SetActorMotion
	move, ok := (<-s.packets).(*packet.MovePlayer)
	if !ok || move.Mode != packet.MoveModeTeleport || move.Yaw != 120 || move.HeadYaw != 120 || move.Pitch != -25 {
		t.Fatalf("unexpected player teleport: %+v", move)
	}

	<-s.packets // SetActorMotion
	actor, ok := (<-s.packets).(*packet.MoveActorAbsolute)
	if !ok || actor.Flags&packet.MoveFlagTeleport == 0 || actor.Rotation != (mgl32.Vec3{-25, 120, 120}) {
		t.Fatalf("unexpected actor teleport: %+v", actor)
	}
}
