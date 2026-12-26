package session

import (
	"slices"
	"testing"

	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestChunkPublisherUpdates verifies that the chunk publisher only moves when the
// player enters another chunk, and that a radius change is sent immediately.
func TestChunkPublisherUpdates(t *testing.T) {
	w := world.Config{Synchronous: true}.New()
	defer w.Close()

	s := &Session{packets: make(chan packet.Packet, 64), maxChunkRadius: 4}
	s.chunkLoader = world.NewLoader(0, w, world.NopViewer{})
	var radius uint32
	// updates returns the positions of all publisher updates sent since the last call.
	updates := func() (positions []protocol.BlockPos) {
		for len(s.packets) > 0 {
			if pk, ok := (<-s.packets).(*packet.NetworkChunkPublisherUpdate); ok {
				positions, radius = append(positions, pk.Position), pk.Radius
			}
		}
		return positions
	}

	err := w.Do(func(tx *world.Tx) {
		c := &positionedControllable{}
		for _, xz := range []float64{24.5, 16.5, 15.5, 0.5, -0.5, -15.5, -16.5} {
			c.pos = mgl64.Vec3{xz, 64, xz}
			s.sendChunks(tx, c)
		}
		want := []protocol.BlockPos{{24, 64, 24}, {15, 64, 15}, {-1, 64, -1}, {-17, 64, -17}}
		if got := updates(); !slices.Equal(got, want) {
			t.Fatalf("expected publisher updates at %v, got %v", want, got)
		}

		request := func(radius int32) error {
			return (&RequestChunkRadiusHandler{}).Handle(&packet.RequestChunkRadius{ChunkRadius: radius}, s, tx, c)
		}
		if err := request(2); err != nil {
			t.Fatal(err)
		}
		if got := updates(); len(got) != 1 || radius != 2<<4 {
			t.Fatalf("expected a publisher update with radius %v after a radius change, got %v with radius %v", 2<<4, got, radius)
		}
		if err := request(2); err != nil {
			t.Fatal(err)
		}
		if n, got := len(s.packets), updates(); n != 1 || len(got) != 0 {
			t.Fatalf("expected an unchanged radius to only be confirmed, got %v packets", n)
		}
		if err := request(-1); err == nil || len(s.packets) != 0 || s.chunkRadius != 2 {
			t.Fatalf("expected a negative radius to be rejected, got error %v and radius %v", err, s.chunkRadius)
		}
	}).Err()
	if err != nil {
		t.Fatal(err)
	}
}

// positionedControllable is a Controllable that only has a position.
type positionedControllable struct {
	Controllable
	pos mgl64.Vec3
}

func (c *positionedControllable) Position() mgl64.Vec3 { return c.pos }
