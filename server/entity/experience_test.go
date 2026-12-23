package entity

import (
	"math"
	"testing"
)

// TestExperienceManagerProgressRoundTrip tests that the progress set with SetProgress is the progress returned by
// Progress, for levels in each of the three experience formulas.
func TestExperienceManagerProgressRoundTrip(t *testing.T) {
	for _, level := range []int{0, 1, 5, 15, 16, 20, 30, 31, 50} {
		for _, progress := range []float64{0, 0.25, 0.5, 0.75} {
			m := NewExperienceManager()
			m.SetLevel(level)
			m.SetProgress(progress)

			if got := m.Level(); got != level {
				t.Errorf("level %d progress %v: Level() = %d, want %d", level, progress, got, level)
			}
			// The experience of a level is a whole number, so the progress can only be accurate to 1/experienceForLevel.
			if got, tolerance := m.Progress(), 1/float64(experienceForLevel(level)); math.Abs(got-progress) > tolerance {
				t.Errorf("level %d: Progress() = %v after SetProgress(%v)", level, got, progress)
			}
		}
	}
}

// TestProgressFromExperience tests the level and progress returned for exact amounts of total experience.
func TestProgressFromExperience(t *testing.T) {
	for _, tc := range []struct {
		experience float64
		level      int
		progress   float64
	}{
		{experience: 0, level: 0, progress: 0},
		{experience: 3.5, level: 0, progress: 0.5},
		{experience: 7, level: 1, progress: 0},
		{experience: float64(experienceForLevels(20)) + 31, level: 20, progress: 0.5},
		{experience: float64(experienceForLevels(40)) + 101, level: 40, progress: 0.5},
	} {
		level, progress := progressFromExperience(tc.experience)
		if level != tc.level || math.Abs(progress-tc.progress) > 1e-9 {
			t.Errorf("progressFromExperience(%v) = (%d, %v), want (%d, %v)", tc.experience, level, progress, tc.level, tc.progress)
		}
	}
}
