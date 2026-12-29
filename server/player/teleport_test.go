package player

import (
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

type teleportViewer struct {
	world.NopViewer
	calls int
	pos   mgl64.Vec3
	rot   cube.Rotation
}

func (v *teleportViewer) ViewEntityTeleport(e world.Entity, pos mgl64.Vec3) {
	v.calls++
	v.pos, v.rot = pos, e.Rotation()
}

type cancelTeleportHandler struct {
	NopHandler
	calls int
}

func (h *cancelTeleportHandler) HandleTeleport(ctx *Context, pos mgl64.Vec3) {
	h.calls++
	ctx.Cancel()
}

func TestTeleportWithRotation(t *testing.T) {
	w := world.Config{Synchronous: true}.New()
	defer w.Close()
	if err := w.Do(func(tx *world.Tx) {
		v := &teleportViewer{}
		loader := world.NewLoader(1, w, v)
		defer loader.Close(tx)
		loader.Load(tx, 1)

		start, dest := mgl64.Vec3{1, 64, 1}, mgl64.Vec3{80, 70, 80}
		initial, target := cube.Rotation{10, 5}, cube.Rotation{-90, 30}
		velocity := mgl64.Vec3{1, 2, 3}
		data := &world.EntityData{Vel: velocity}
		Config{Position: start, Rotation: initial, FallDistance: 5}.Apply(data)
		p := Type.Open(tx, nil, data).(*Player)
		h := &cancelTeleportHandler{}
		p.Handle(h)
		p.Teleport(dest)
		p.TeleportWithRotation(dest, target)
		if h.calls != 2 || v.calls != 0 || p.Position() != start || p.Rotation() != initial || p.Velocity() != velocity || p.FallDistance() != 5 {
			t.Error("cancelled teleports should call the handler once each and preserve state without notifying viewers")
		}
		p.Handle(nil)

		e := entity.Open(tx, nil, &world.EntityData{Pos: start, Rot: initial, Vel: velocity})
		for _, subject := range []interface {
			world.Entity
			Teleport(mgl64.Vec3)
			TeleportWithRotation(mgl64.Vec3, cube.Rotation)
		}{p, e} {
			v.calls = 0
			near := mgl64.Vec3{2, 65, 2}
			subject.Teleport(near)
			if subject.Position() != near || subject.Rotation() != initial || v.calls != 1 || v.pos != near || v.rot != initial {
				t.Errorf("%T.Teleport did not preserve rotation or sync the viewer", subject)
			}
			if subject == p {
				p.SetVelocity(velocity)
				p.fallDistance = 5
			}
			subject.TeleportWithRotation(dest, target)
			if subject.Position() != dest || subject.Rotation() != target || v.calls != 2 || v.pos != dest || v.rot != target {
				t.Errorf("%T.TeleportWithRotation did not sync the new position and rotation to the source viewer", subject)
			}
		}
		if p.Velocity() != (mgl64.Vec3{}) || p.FallDistance() != 0 || e.Velocity() != velocity {
			t.Error("teleports should reset player velocity and fall distance and preserve entity velocity")
		}
	}).Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}
