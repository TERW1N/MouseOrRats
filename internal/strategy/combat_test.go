package strategy

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func combatConfig(mode string) game.Config {
	cfg := game.DefaultConfig()
	cfg.CombatMode = mode
	return cfg
}

func TestCombatPolicy(t *testing.T) {
	for _, tc := range []struct {
		name           string
		edit           func(*game.World)
		hybrid, hunter bool
	}{
		{"outer ring", func(*game.World) {}, true, true},
		{"last immune turn", func(w *game.World) { w.Mice[0].ImmunityTurns = 1 }, true, true},
		{"two immune turns", func(w *game.World) { w.Mice[0].ImmunityTurns = 2; w.Enemy[0].Facing = game.Up }, false, true},
		{"immune backstab", func(w *game.World) { w.Mice[0].ImmunityTurns = 7 }, false, true},
		{"immune flank", func(w *game.World) { w.Mice[0].ImmunityTurns = 7; w.Enemy[0].Facing = game.Up }, false, false},
		{"immune finish", func(w *game.World) { w.Mice[0].ImmunityTurns = 7; w.Enemy[0].HP = 20 }, true, true},
		{"protected target", func(w *game.World) { w.Enemy[0].ImmunityTurns = 1 }, false, false},
		{"ally sight", func(w *game.World) { w.Enemy[0].SeenBy = []string{"b"} }, false, false},
		{"cooldown", func(w *game.World) { w.Mice[0].DashCooldown = 1 }, false, false},
		{"one coin", func(w *game.World) { w.Mice[0].Pocket.Coins = 1 }, true, true},
		{"two coins even to finish", func(w *game.World) { w.Mice[0].Pocket.Coins = 2; w.Enemy[0].HP = 20 }, false, true},
		{"one coin confirmed", func(w *game.World) { w.Mice[0].Pocket.Coins = 1; w.Confirmed = []p{{80, 80}} }, false, true},
		{"retreat", func(w *game.World) { w.Mice[0].HP = 30 }, true, false},
		{"heal first", func(w *game.World) { w.Mice[0].HP = 50; w.Mice[0].Pocket.Cheese = 1 }, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for mode, want := range map[string]bool{game.CombatHybrid: tc.hybrid, game.CombatRingHunter: tc.hunter} {
				w := attackLane(5)
				w.Mice[0].Position = p{50, 80}
				tc.edit(w)
				a := plannedDash(t, w, combatConfig(mode))
				if (a.Target != "") != want {
					t.Fatal(mode, a)
				}
			}
		})
	}
}

func TestCombatLanding(t *testing.T) {
	stop := p{59, 80}
	for _, tc := range []struct {
		name string
		edit func(*game.World)
	}{
		{"hard capped", func(w *game.World) { w.Mice[0].Equipment.Cap = 1; w.BallDangerHard[stop] = 1 }},
		{"soft wounded", func(w *game.World) { w.Mice[0].HP = 75; w.BallDangerSoft = map[p]bool{stop: true} }},
		{"cooling hatch", func(w *game.World) { w.TrapsKnown[stop] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 4} }},
		{"cooling teleport", func(w *game.World) { w.TrapsKnown[stop] = game.Trap{Type: "teleport", ActiveAgainTurn: w.TurnNo + 5} }},
		{"new caution healthy", func(w *game.World) { w.TempTrapCaution = map[p]int{stop: w.TurnNo - 1} }},
		{"unknown step", func(w *game.World) { delete(w.Grid, p{58, 80}) }},
		{"unknown marker", func(w *game.World) { delete(w.Grid, p{60, 80}) }},
		{"cooldown projection", func(w *game.World) { w.Mice[0].HP = 50; w.DashNextSoft = map[p]bool{stop: true} }},
		{"lost immunity", func(w *game.World) {
			w.Mice[0].ImmunityTurns = 1
			w.Mice[0].HP = 50
			w.DashHits[stop] = [4]int{0, 1, 0, 0}
		}},
		{"exit before damage", func(w *game.World) {
			w.Mice[0].HP = 50
			w.Mice[0].Pocket.Coins = 1
			w.Confirmed = []p{stop}
			w.Grid[stop] = game.Cell{Kind: game.ExitConfirmed}
			w.DashHits[stop] = [4]int{0, 1, 0, 0}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{game.CombatHybrid, game.CombatRingHunter} {
				w := attackLane(5)
				w.DashHits = make(map[p][4]int)
				tc.edit(w)
				if a := plannedDash(t, w, combatConfig(mode)); a.Target != "" || a.Boost {
					t.Fatal(mode, a)
				}
			}
		})
	}
}

func TestOnlyThreatException(t *testing.T) {
	for _, other := range []bool{false, true} {
		w := attackLane(5)
		w.Mice[0].HP = 50
		w.Enemy[0].HP, w.Enemy[0].DashCooldown, w.Enemy[0].Facing = 20, 1, game.Left
		if other {
			e := w.Enemy[0]
			e.ID, e.Position, e.SeenBy = "other", p{63, 80}, nil
			w.Enemy = append(w.Enemy, e)
		}
		a := plannedDash(t, w, combatConfig(game.CombatHybrid))
		if (a.Target == "v") == other {
			t.Fatal(other, a)
		}
	}
}

func huntingGround(mice ...game.Mouse) *game.World {
	w := ground(0, 0, mice...)
	w.Size = &[2]int{161, 161}
	w.Estimate = game.Estimate{Valid: true, Center: p{80, 80}, Radius: 80, Method: "arena size"}
	for x := 96; x <= 160; x++ {
		for y := 43; y <= 117; y++ {
			w.Grid[p{x, y}] = game.Cell{Kind: game.Floor}
		}
	}
	for i := range w.Mice {
		w.Mice[i].Speed = 8
	}
	return w
}

func focusArena(hp, armor int) *game.World {
	w := huntingGround(m("a", 134, 80, 0), m("b", 140, 74, 0), m("c", 140, 86, 0), m("d", 133, 80, 0))
	e := m("victim", 140, 80, 0)
	e.Facing, e.DashCooldown, e.HP, e.Equipment.Armor = game.Right, 3, hp, armor
	for i, dir := range []game.Dir{game.Right, game.Down, game.Up, game.Right} {
		w.Mice[i].Facing = dir
	}
	w.Enemy = []game.EnemyMouse{{Mouse: e, SeenBy: []string{"a", "b", "c", "d"}}}
	return w
}

func TestCombatFocusUniqueStopsAndRemainingHP(t *testing.T) {
	for _, tc := range []struct{ hp, armor, count int }{{100, 0, 3}, {80, 0, 2}, {50, 0, 1}, {50, 1, 2}, {100, 1, 3}} {
		for _, mode := range []string{game.CombatRingHunter, game.CombatHybrid} {
			var want map[string]game.MouseAction
			for _, reverse := range []bool{false, true} {
				w := focusArena(tc.hp, tc.armor)
				if reverse {
					slices.Reverse(w.Mice)
				}
				d := plan(t, w, combatConfig(mode))
				actions := map[string]game.MouseAction{}
				stops := map[p]bool{}
				for i, a := range d.Mice {
					if a.ID != w.Mice[i].ID {
						t.Fatal("arena order")
					}
					actions[a.ID] = a
					if a.Target == "" {
						continue
					}
					stop := a.Landing(w.Mice[i].Position)
					if stops[stop] || stop.Add(w.Mice[i].Facing.Delta()) != w.Enemy[0].Position || d.Goals[a.ID].Target != stop {
						t.Fatal("strike geometry", a, stop)
					}
					stops[stop] = true
				}
				if len(stops) != tc.count || !stops[p{139, 80}] {
					t.Fatalf("%s %+v: stops=%v actions=%+v", mode, tc, stops, actions)
				}
				if reverse && !reflect.DeepEqual(want, actions) {
					t.Fatal("order dependence", want, actions)
				}
				want = actions
			}
		}
	}
}

func TestCombatPlannerModeChange(t *testing.T) {
	w := attackLane(5)
	var pl Planner
	for _, mode := range []string{game.CombatRingHunter, game.CombatHybrid, game.CombatOff} {
		w.TurnNo++
		d := pl.Decide(context.Background(), w, combatConfig(mode))
		if len(d.Mice) != 1 || (d.Mice[0].Target != "") != (mode != game.CombatOff) {
			t.Fatal(mode, d)
		}
		if mode != game.CombatRingHunter && pl.routes["a"].patrol.turn != 0 {
			t.Fatal("stale patrol", mode)
		}
		if mode == game.CombatOff && d.Goals["a"].Mode == "dash" {
			t.Fatal(d)
		}
	}
}

func TestRejectedStrikeRetainsOriginalWalkAndNoDamage(t *testing.T) {
	w := focusArena(20, 0)
	// Simulate a late reservation invisible to the candidate scorer. The
	// first backstab conflicts with the walker, the flank must still finish.
	w.Mice = w.Mice[:3]
	w.Mice[2].Position, w.Mice[2].DashCooldown = p{139, 81}, 1
	cfg := combatConfig(game.CombatHybrid)
	walk := game.MouseAction{ID: "a", Path: []p{{133, 80}, {132, 80}}}
	d := dispatch{w: w, cfg: cfg, nav: &FlatNav{}, bypass: &localSearch{}, ends: map[p]string{}, result: game.TickDecision{
		Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{walk, {ID: "b"}, {ID: "c", Path: []p{{139, 80}}}}},
		Goals:   map[string]game.Goal{},
	}}
	d.nav.sync(w, cfg)
	for i, v := range w.Mice {
		d.jobs = append(d.jobs, job{mouse: v, route: &routeState{}, action: d.result.Mice[i]})
	}
	d.focusFire()
	if !reflect.DeepEqual(d.result.Mice[0], walk) || d.result.Mice[1].Target != "victim" {
		t.Fatal(d.result)
	}
	if _, notes := rules.ValidateAndSanitize(w, d.result); len(notes) > 0 {
		t.Fatal(notes)
	}
}

func TestCombatOffOverridesLegacyDash(t *testing.T) {
	for _, selective := range []bool{false, true} {
		w := attackLane(5)
		w.Enemy[0].HP = 20
		cfg := combatConfig(game.CombatOff)
		cfg.EnableAntiVibecoderDash = true
		cfg.SelectiveDash = selective
		d := new(Planner).Decide(context.Background(), w, cfg)
		if len(d.Mice) != 1 || d.Mice[0].Target != "" || d.Goals["a"].Mode == "dash" {
			t.Fatalf("off with legacy dash, selective=%v: %+v", selective, d)
		}
	}
}
