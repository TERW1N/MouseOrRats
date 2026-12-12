package world

import (
	"testing"

	"datsescape/internal/game"
)

func TestProjectDashesSpeed8Allocs(t *testing.T) {
	m := game.Mouse{Speed: 10, Facing: game.Right, Equipment: game.Equipment{Boots: 1}, Pocket: game.Pocket{Cheese: 1}}
	w := game.World{Snapshot: game.Snapshot{Enemy: []game.EnemyMouse{{Mouse: m}}}}
	// AllocsPerRun warms the result maps before measuring the BFS.
	if got := testing.AllocsPerRun(25, func() { ProjectDashes(&w) }); got != 0 {
		t.Fatalf("full 16-step projection: %v allocations per call after warm-up", got)
	}
}

func TestProjectDashesSpeed8(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		speed, boots, cheese, reach int
	}{
		{"base", 8, 0, 0, 11},
		{"cheese", 8, 0, 1, 14},
		{"boots", 10, 1, 0, 13},
		{"both", 10, 1, 1, 16},
		{"fallback", 0, 0, 0, 11},
		{"fallback-both", 0, 1, 1, 16},
		{"negative-speed", -1, 1, 0, 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := game.Mouse{ID: "enemy", Position: point{20, 20}, Speed: tc.speed, Facing: game.Right}
			m.Equipment.Boots, m.Pocket.Cheese = tc.boots, tc.cheese
			w := game.World{Snapshot: game.Snapshot{Size: &[2]int{41, 41}, Enemy: []game.EnemyMouse{{Mouse: m}}}}
			ProjectDashes(&w)
			// On open ground the landing is one cell behind the target.
			// At reach 16 the rightmost landing uses bit 32 of its row.
			for x := -18; x <= 18; x++ {
				for y := -18; y <= 18; y++ {
					q := m.Position.Add(point{x, y})
					want := x >= 0 && m.Position.Dist(q.Sub(point{1, 0})) <= tc.reach
					var hits [4]int
					if want {
						hits[1] = 1 // Right
					}
					if w.DashDanger[q] != want || w.DashHits[q] != hits {
						t.Fatalf("target %v: danger=%t, hits=%v, want %t, %v", q, w.DashDanger[q], w.DashHits[q], want, hits)
					}
				}
			}
			w.Enemy[0].DashCooldown = 1
			ProjectDashes(&w)
			last := m.Position.Add(point{tc.reach + 1, 0})
			if len(w.DashDanger) != 0 || len(w.DashHits) != 0 || !w.DashNextSoft[last] || w.DashNextSoft[last.Add(point{1, 0})] {
				t.Fatal("incorrect cooldown projection at", last)
			}
			w.Enemy = nil
			ProjectDashes(&w)
			if len(w.DashNextSoft) != 0 {
				t.Fatal("stale threat after the enemy disappeared")
			}
		})
	}
}
