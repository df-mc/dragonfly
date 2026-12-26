package cmd_test

import (
	"testing"

	"github.com/df-mc/dragonfly/server/cmd"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
)

type testSource struct{}

func (testSource) Position() mgl64.Vec3          { return mgl64.Vec3{} }
func (testSource) SendCommandOutput(*cmd.Output) {}

// runs is the number of times that a testRunnable was run.
var runs int

type testRunnable[T float32 | float64 | mgl64.Vec3] struct{ Value T }

func (testRunnable[T]) Run(cmd.Source, *cmd.Output, *world.Tx) { runs++ }

// TestFloatArgumentsMustBeFinite verifies that commands never run with NaN or infinite arguments.
func TestFloatArgumentsMustBeFinite(t *testing.T) {
	for args, want := range map[string]int{"1.5": 2, "NaN": 0, "inf": 0, "-Infinity": 0, "1 2 3": 1, "1 NaN 3": 0, "1 2 inf": 0} {
		runs = 0
		for _, r := range []cmd.Runnable{testRunnable[float32]{}, testRunnable[float64]{}, testRunnable[mgl64.Vec3]{}} {
			cmd.New("test", "", nil, r).Execute(args, testSource{}, nil)
		}
		if runs != want {
			t.Errorf("%q: expected %v commands to run, got %v", args, want, runs)
		}
	}
}
