package rules

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"datsescape/internal/game"
)

func dashLane(speed, n int, boost bool) (*game.World, game.MouseAction) {
	m := game.Mouse{ID: "m", Position: p{2, 4}, Speed: speed, HP: 100, Facing: game.Right}
	m.Pocket.Cheese = 1
	if speed == 7 || speed == 10 {
		m.Equipment.Boots = 1
	}
	w := &game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 80, Mice: []game.Mouse{m}}, Grid: game.Grid{}}
	a := game.MouseAction{ID: m.ID, Target: "e", Boost: boost}
	for i := 0; i <= n; i++ {
		q := m.Position.Add(p{i, 0})
		w.Grid[q] = game.Cell{Kind: game.Floor}
		if i > 0 {
			a.Path = append(a.Path, q)
		}
	}
	w.Enemy = []game.EnemyMouse{{Mouse: game.Mouse{ID: "e", Position: p{2 + n, 4}, HP: 50, Facing: game.Right}, SeenBy: []string{"other", m.ID}, TeamID: "rival"}}
	return w, a
}

func TestDashWireLimits(t *testing.T) {
	for _, tc := range []struct{ speed, plain, boosted int }{{5, 9, 12}, {7, 11, 14}, {8, 12, 15}, {10, 14, 17}} {
		for _, boost := range []bool{false, true} {
			limit := tc.plain
			if boost {
				limit = tc.boosted
			}
			for _, length := range []int{1, limit, limit + 1} {
				t.Run(fmt.Sprintf("speed%d/boost%t/path%d", tc.speed, boost, length), func(t *testing.T) {
					w, a := dashLane(tc.speed, length, boost)
					d, notes := validate(w, a)
					if length <= limit {
						if len(notes) != 0 || !reflect.DeepEqual(d.Mice, []game.MouseAction{a}) {
							t.Fatal(d, notes)
						}
					} else if len(notes) == 0 || len(d.Mice) != 1 || d.Mice[0].Target != "" || d.Mice[0].Boost || !slices.Equal(d.Mice[0].Path, a.Path[:tc.speed]) {
						t.Fatal(d, notes)
					}
				})
			}
		}
	}
}

func TestInvalidDashFallsBackToOrdinaryPrefix(t *testing.T) {
	for name, edit := range map[string]func(*game.World, *game.MouseAction){
		"cooldown":       func(w *game.World, _ *game.MouseAction) { w.Mice[0].DashCooldown = 1 },
		"enemy immunity": func(w *game.World, _ *game.MouseAction) { w.Enemy[0].ImmunityTurns = 1 },
		"dead":           func(w *game.World, _ *game.MouseAction) { w.Enemy[0].HP = 0 },
		"friendly":       func(w *game.World, _ *game.MouseAction) { w.Mice = append(w.Mice, w.Enemy[0].Mouse) },
		"unknown":        func(_ *game.World, a *game.MouseAction) { a.Target = "gone" },
		"team vision":    func(w *game.World, _ *game.MouseAction) { w.Enemy[0].SeenBy = []string{"other"} },
		"cheese":         func(w *game.World, _ *game.MouseAction) { w.Mice[0].Pocket.Cheese = 0 },
		"turn":           func(_ *game.World, a *game.MouseAction) { a.Facing = game.Left },
		"heal":           func(_ *game.World, a *game.MouseAction) { a.Heal = 1 },
		"empty":          func(_ *game.World, a *game.MouseAction) { a.Path = nil },
		"gap":            func(_ *game.World, a *game.MouseAction) { a.Path = slices.Delete(a.Path, 1, 2) },
		"wrong strike":   func(w *game.World, _ *game.MouseAction) { w.Mice[0].Facing = game.Up },
		"wrong marker":   func(_ *game.World, a *game.MouseAction) { a.Path[len(a.Path)-1] = p{6, 5} },
		"wall":           func(w *game.World, a *game.MouseAction) { w.Grid[a.Path[1]] = game.Cell{Kind: game.Wall} },
		"spawn":          func(w *game.World, a *game.MouseAction) { w.Grid[a.Path[2]] = game.Cell{Kind: game.Spawn} },
		"marker spawn":   func(w *game.World, _ *game.MouseAction) { w.Grid[w.Enemy[0].Position] = game.Cell{Kind: game.Spawn} },
		"ball with cap": func(w *game.World, a *game.MouseAction) {
			w.Mice[0].Equipment.Cap = 1
			w.BallDangerHard = map[p]int{a.Path[2]: 1}
		},
		"lethal soft ball": func(w *game.World, a *game.MouseAction) {
			w.Mice[0].HP = 75
			w.BallDangerSoft = map[p]bool{a.Path[2]: true}
		},
		"active hatch": func(w *game.World, a *game.MouseAction) { w.TrapsKnown = map[p]game.Trap{a.Path[2]: {Type: "hatch"}} },
		"rearming stop": func(w *game.World, a *game.MouseAction) {
			w.TrapsKnown = map[p]game.Trap{a.Path[3]: {Type: "teleport", ActiveAgainTurn: w.TurnNo + 1}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, a := dashLane(8, 5, true)
			edit(w, &a)
			d, notes := validate(w, a)
			if len(notes) == 0 {
				t.Fatal("accepted illegal dash", d)
			}
			for _, b := range d.Mice {
				if b.Target != "" || b.Boost || b.Heal != 0 || b.Facing != "" || len(b.Path) > w.Mice[0].Speed || slices.Contains(b.Path, w.Enemy[0].Position) {
					t.Fatal(b, notes)
				}
			}
			if name == "cooldown" && (len(d.Mice) != 1 || !slices.Equal(d.Mice[0].Path, a.Path[:4])) {
				t.Fatal("lost safe fallback", d)
			}
			if again, warnings := ValidateAndSanitize(w, d); len(warnings) != 0 || !reflect.DeepEqual(again.Command, d.Command) {
				t.Fatal("unstable fallback", again, warnings)
			}
		})
	}
}

func TestDashLandingConflicts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		n           int
		start, walk p
		dash        bool
	}{
		{"marker is not reserved", 4, p{6, 5}, p{6, 4}, true},
		{"shorter walk owns stop", 4, p{5, 5}, p{5, 4}, false},
		{"ally still at dash phase", 4, p{5, 4}, p{5, 5}, false},
		{"stationary strike owns cell", 1, p{2, 5}, p{2, 4}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, a := dashLane(8, tc.n, true)
			w.Mice = append(w.Mice, game.Mouse{ID: "ally", Position: tc.start, Speed: 8, HP: 100})
			b := game.MouseAction{ID: "ally", Path: []p{tc.walk}}
			d, notes := validate(w, a, b)
			if len(d.Mice) == 0 || d.Mice[0].ID != a.ID || (d.Mice[0].Target != "") != tc.dash || d.Mice[0].Boost != tc.dash {
				t.Fatal(d, notes)
			}
			if tc.walk == w.Enemy[0].Position && (len(notes) != 0 || len(d.Mice) != 2) {
				t.Fatal(d, notes)
			}
			if len(d.Mice) > 1 && !tc.dash && slices.Contains(d.Mice[0].Path, tc.walk) {
				t.Fatal("shared landing", d)
			}
			if tc.n == 1 && len(d.Mice) != 1 {
				t.Fatal(d)
			}
		})
	}
}

func TestDashCollisionRevalidatesWalkingLimitAndCascade(t *testing.T) {
	w, a := dashLane(8, 12, true)
	// A short walk owns the dash stop. The eight-step fallback would
	// hit an omitted stationary ally, so it must be shortened again.
	w.Mice = append(w.Mice, game.Mouse{ID: "b", HP: 100, Speed: 8, Position: p{13, 5}},
		game.Mouse{ID: "c", HP: 100, Speed: 8, Position: p{10, 4}})
	d, notes := validate(w, a, game.MouseAction{ID: "b", Path: []p{{13, 4}}})
	if len(notes) < 2 || len(d.Mice) != 2 || d.Mice[0].Target != "" || d.Mice[0].Boost || !slices.Equal(d.Mice[0].Path, a.Path[:7]) {
		t.Fatal(d, notes)
	}
}

func TestEmergencyWalkHonorsDashStop(t *testing.T) {
	w, a := dashLane(8, 4, false)
	start := p{5, 5}
	w.Mice = append(w.Mice, game.Mouse{ID: "b", HP: 50, Speed: 1, Position: start})
	w.BallDangerHard = map[p]int{start: 1}
	w.Grid[p{6, 5}] = game.Cell{Kind: game.Wall}
	w.Grid[p{4, 5}] = game.Cell{Kind: game.Wall}
	w.Grid[p{5, 6}] = game.Cell{Kind: game.Floor}
	d, notes := validate(w, a)
	if len(notes) != 1 || len(d.Mice) != 2 || d.Mice[0].Target != a.Target || !slices.Equal(d.Mice[1].Path, []p{{5, 6}}) {
		t.Fatal(d, notes)
	}
}
func TestOwnImmunityDoesNotInvalidateDash(t *testing.T) {
	w, a := dashLane(8, 5, true)
	w.Mice[0].ImmunityTurns = 7
	d, notes := validate(w, a)
	if len(notes) > 0 || !reflect.DeepEqual(d.Mice, []game.MouseAction{a}) {
		t.Fatal(d, notes)
	}
}
