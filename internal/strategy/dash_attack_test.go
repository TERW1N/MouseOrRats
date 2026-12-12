package strategy

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

// Exercise the retired scorer in isolation. Only CombatMode enables planner attacks.
func legacyDash(w *game.World, selective bool) game.MouseAction {
	cfg := game.DefaultConfig()
	cfg.SelectiveDash = selective
	d := dispatch{w: w, cfg: cfg, nav: &FlatNav{}, bypass: &localSearch{}}
	d.nav.sync(w, cfg)
	m := w.Mice[0]
	j := job{mouse: m, spawn: w.MouseSpawn[m.ID] == game.SpawnInside}
	d.considerDash(&j)
	return j.action
}

func attackLane(distance int) *game.World {
	me := m("a", 55, 80, 0)
	me.Facing, me.Speed = game.Right, 8
	w := ground(0, 0, me)
	w.Size = &[2]int{161, 161}
	w.Estimate = game.Estimate{Valid: true, Center: p{80, 80}, Radius: 80, Method: "arena size"}
	for x := 0; x <= 100; x++ {
		w.Grid[p{x, 80}] = game.Cell{Kind: game.Floor}
	}
	e := m("v", 55+distance, 80, 0)
	e.Facing, e.DashCooldown, e.Speed = game.Right, 3, 8
	w.Enemy = []game.EnemyMouse{{Mouse: e, SeenBy: []string{"a"}, TeamID: "rival"}}
	return w
}

func plannedDash(t *testing.T, w *game.World, cfg game.Config) game.MouseAction {
	t.Helper()
	d := new(Planner).Decide(context.Background(), w, cfg)
	safe, n := rules.ValidateAndSanitize(w, d)
	if len(n) != 0 || d.Recall {
		t.Fatal(d, n)
	}
	for _, a := range safe.Mice {
		if a.ID != "a" {
			continue
		}
		if a.Target != "" {
			stop := w.Mice[0].Position
			if len(a.Path) > 1 {
				stop = a.Path[len(a.Path)-2]
			}
			if g := d.Goals[a.ID]; g.Target != stop || g.Mode != "dash" {
				t.Fatal("goal must be actual landing", g, a)
			}
		}
		return a
	}
	return game.MouseAction{}
}

func TestAggressiveDashGuards(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*game.World)
		want bool
	}{
		{"ordinary unladen enemy", func(*game.World) {}, true},
		{"ring boundary", func(w *game.World) { w.Mice[0].Position = p{50, 80} }, false},
		{"inside by one", func(w *game.World) { w.Mice[0].Position = p{51, 80} }, true},
		{"own immunity", func(w *game.World) { w.Mice[0].ImmunityTurns = 1 }, false},
		{"cooldown", func(w *game.World) { w.Mice[0].DashCooldown = 1 }, false},
		{"spawn", func(w *game.World) { w.MouseSpawn = map[string]game.SpawnState{"a": game.SpawnInside} }, false},
		{"enemy immunity", func(w *game.World) { w.Enemy[0].ImmunityTurns = 1 }, false},
		{"armor", func(w *game.World) { w.Enemy[0].Equipment.Armor = 1 }, false},
		{"remote sight", func(w *game.World) { w.Enemy[0].SeenBy = []string{"b"} }, false},
		{"unsafe stop", func(w *game.World) { w.TrapsKnown[p{59, 80}] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1} }, false},
		{"hard even capped", func(w *game.World) { w.Mice[0].Equipment.Cap = 1; w.BallDangerHard[p{58, 80}] = 1 }, false},
		{"soft wounded", func(w *game.World) { w.Mice[0].HP = 75; w.BallDangerSoft = map[p]bool{{58, 80}: true} }, false},
		{"soft capped", func(w *game.World) {
			w.Mice[0].HP = 75
			w.Mice[0].Equipment.Cap = 1
			w.BallDangerSoft = map[p]bool{{58, 80}: true}
		}, true},
		{"soft healthy", func(w *game.World) { w.Mice[0].HP = 76; w.BallDangerSoft = map[p]bool{{58, 80}: true} }, true},
		{"caution", func(w *game.World) { w.Mice[0].Pocket.Coins = 1; w.TempTrapCaution = map[p]int{{58, 80}: w.TurnNo - 4} }, false},
		{"target hazard is not traversed", func(w *game.World) { w.BallDangerHard[w.Enemy[0].Position] = 1 }, true},
		{"lethal response", func(w *game.World) { w.Mice[0].HP = 50; w.DashHits = map[p][4]int{{59, 80}: {0, 1, 0, 0}} }, false},
		{"survive by one", func(w *game.World) { w.Mice[0].HP = 51; w.DashHits = map[p][4]int{{59, 80}: {0, 1, 0, 0}} }, true},
		{"full before confirmation", func(w *game.World) { w.Mice[0].Pocket.Coins = 4 }, true},
		{"full courier", func(w *game.World) { w.Mice[0].Pocket.Coins = 4; w.Confirmed = []p{{80, 80}} }, false},
		{"courier pinata", func(w *game.World) {
			w.Mice[0].Pocket.Coins = 4
			w.Confirmed = []p{{80, 80}}
			w.Enemy[0].HP = 20
			w.Enemy[0].Pocket.Coins = 2
		}, true},
		{"courier blocker", func(w *game.World) {
			w.Mice[0].Pocket.Coins = 4
			w.Confirmed = []p{{80, 80}}
			w.Enemy[0].Facing = game.Left
			w.Enemy[0].DashCooldown = 1
		}, true},
		{"courier nonthreat", func(w *game.World) {
			w.Mice[0].Pocket.Coins = 4
			w.Confirmed = []p{{80, 80}}
			w.Enemy[0].DashCooldown = 1
			w.Enemy[0].Position = p{65, 80}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := attackLane(5)
			tc.edit(w)
			a := legacyDash(w, false)
			if (a.Target == "v") != tc.want || a.Boost {
				t.Fatal(a)
			}
		})
	}
}

func TestDashCheeseAndStop(t *testing.T) {
	for _, tc := range []struct {
		distance, ours, coins, hp, cheese, cd int
		want, boost                           bool
	}{
		{1, 0, 0, 100, 0, 0, true, false},
		{12, 1, 2, 20, 0, 3, true, false},
		{13, 0, 2, 20, 0, 3, false, false},
		{15, 1, 2, 20, 0, 3, true, true},
		{16, 2, 2, 20, 0, 3, false, false},
		{13, 2, 0, 20, 0, 3, false, false},
		{13, 2, 1, 100, 0, 0, true, true},
		{13, 1, 2, 20, 1, 3, false, false},
		{13, 1, 2, 20, 0, 0, false, false},
		{13, 1, 2, 50, 0, 3, false, false},
	} {
		w := attackLane(tc.distance)
		w.Mice[0].Pocket.Cheese = tc.ours
		e := &w.Enemy[0]
		e.Pocket.Coins, e.HP, e.Pocket.Cheese, e.DashCooldown = tc.coins, tc.hp, tc.cheese, tc.cd
		a := legacyDash(w, false)
		if (a.Target == "v") != tc.want || a.Boost != tc.boost || tc.want && (len(a.Path) != tc.distance || a.Path[tc.distance-1] != e.Position) {
			t.Fatal(tc, a)
		}
	}
}

func TestDashDetourAndPriority(t *testing.T) {
	w := attackLane(5)
	for x := 55; x <= 66; x++ {
		w.Grid[p{x, 79}] = game.Cell{Kind: game.Floor}
	}
	w.TrapsKnown[p{57, 80}] = game.Trap{Type: "teleport"}
	a := legacyDash(w, false)
	if a.Target != "v" || len(a.Path) != 7 || slices.Contains(a.Path, p{57, 80}) {
		t.Fatal(a)
	}
	rich := w.Enemy[0]
	rich.ID, rich.Position, rich.Pocket.Coins = "rich", p{62, 79}, 4
	kill := rich
	kill.ID, kill.Position, kill.Pocket.Coins, kill.HP = "kill", p{65, 79}, 1, 20
	w.Enemy = append(w.Enemy, rich)
	if a := legacyDash(w, false); a.Target != "rich" {
		t.Fatal(a)
	}
	w.Enemy = append(w.Enemy, kill)
	a = legacyDash(w, false)
	slices.Reverse(w.Enemy)
	b := legacyDash(w, false)
	if a.Target != "kill" || !reflect.DeepEqual(a, b) {
		t.Fatal(a, b)
	}
}

func TestDashSettings(t *testing.T) {
	cfg := game.DefaultConfig()
	if cfg.EnableAntiVibecoderDash || cfg.SelectiveDash {
		t.Fatal("defaults")
	}
	w := attackLane(5)
	cfg.EnableAntiVibecoderDash = false
	if a := plannedDash(t, w, cfg); a.Target != "" {
		t.Fatal(a)
	}
	if a := legacyDash(w, true); a.Target != "" {
		t.Fatal(a)
	}
	for _, tc := range []struct{ hp, coins, cd int }{{50, 0, 2}, {100, 2, 2}, {100, 0, 1}} {
		w := attackLane(5)
		w.Enemy[0].HP, w.Enemy[0].Pocket.Coins, w.Enemy[0].DashCooldown = tc.hp, tc.coins, tc.cd
		if a := legacyDash(w, true); a.Target != "v" {
			t.Fatal(tc, a)
		}
	}
}

func TestDashKeepsRecordedBanks(t *testing.T) {
	// Minimal corridors from the two deliveries, with an additional visible
	// kill to make the priority decision observable even under pressure.
	for _, tc := range []struct {
		round  string
		turn   int
		start  p
		facing game.Dir
		path   []p
	}{
		{"18545", 323, p{403, 412}, game.Right, []p{{404, 412}, {405, 412}, {406, 412}, {407, 412}, {408, 412}, {409, 412}}},
		{"18551", 566, p{407, 416}, game.Up, []p{{407, 415}, {408, 415}, {409, 415}, {410, 415}, {411, 415}, {411, 414}, {411, 413}}},
	} {
		t.Run(tc.round, func(t *testing.T) {
			courier := m("a", tc.start[0], tc.start[1], 7)
			courier.Speed, courier.Facing, courier.Equipment = 7, tc.facing, game.Equipment{Belt: 1, Boots: 1, Armor: 1}
			w := ground(0, 0, courier)
			w.RoundID, w.TurnNo, w.Size = tc.round, tc.turn, &[2]int{823, 823}
			w.Estimate = game.Estimate{Center: p{411, 411}, Radius: 411, Valid: true, Method: "arena size"}
			w.Grid[tc.start] = game.Cell{Kind: game.Floor}
			for _, q := range tc.path {
				w.Grid[q] = game.Cell{Kind: game.Floor}
			}
			exit := tc.path[len(tc.path)-1]
			w.Grid[exit] = game.Cell{Kind: game.ExitConfirmed}
			w.Confirmed = []p{exit}
			if tc.turn == 323 {
				w.EvacuationCells = w.Confirmed
			} else {
				w.TrapsKnown[p{411, 415}] = game.Trap{Type: "teleport", ActiveAgainTurn: 570}
			}
			v := m("v", tc.path[0][0], tc.path[0][1], 3)
			v.HP, v.DashCooldown, v.Facing = 20, 2, tc.facing
			w.Enemy = []game.EnemyMouse{{Mouse: v, SeenBy: []string{"a"}}}
			if a := plannedDash(t, w, combatConfig(game.CombatHybrid)); a.Target != "" || !slices.Equal(a.Path, tc.path) {
				t.Fatal(a)
			}
		})
	}
}

func TestDashAttackAnglesAndSelectiveThreshold(t *testing.T) {
	for _, tc := range []struct {
		facing game.Dir
		damage int
	}{{game.Right, 50}, {game.Up, 30}, {game.Down, 30}, {game.Left, 20}} {
		for _, extra := range []int{0, 1} {
			w := attackLane(4)
			w.Enemy[0].Facing, w.Enemy[0].HP = tc.facing, tc.damage+extra
			if a := legacyDash(w, true); (a.Target != "") != (extra == 0) {
				t.Fatalf("facing=%s hp=%d action=%+v", tc.facing, tc.damage+extra, a)
			}
		}
	}
}

func TestDashReservesActualStopByID(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		w := attackLane(6)
		b := w.Mice[0]
		b.ID, b.Position = "b", p{54, 80}
		w.Mice = append(w.Mice, b)
		w.Enemy[0].SeenBy = []string{"a", "b"}
		if reverse {
			slices.Reverse(w.Mice)
		}
		d := new(Planner).Decide(context.Background(), w, combatConfig(game.CombatHybrid))
		safe, notes := rules.ValidateAndSanitize(w, d)
		if len(notes) != 0 || len(safe.Mice) != 2 {
			t.Fatal(d, notes)
		}
		for i, a := range safe.Mice {
			if a.ID != w.Mice[i].ID || (a.Target != "") != (a.ID == "a") {
				t.Fatal(safe.Mice)
			}
			end := a.Landing(w.Mice[i].Position)
			if (end == (p{60, 80})) != (a.ID == "a") {
				t.Fatal(end, safe.Mice)
			}
		}
	}
}

func TestDashNoFogOrBlockedStops(t *testing.T) {
	for _, kind := range []game.CellKind{game.Unknown, game.Wall, game.Spawn} {
		w := attackLane(5)
		w.Grid[p{59, 80}] = game.Cell{Kind: kind}
		if a := plannedDash(t, w, combatConfig(game.CombatHybrid)); a.Target != "" {
			t.Fatal(kind, a)
		}
	}
	w := attackLane(5)
	w.Enemy = append(w.Enemy, game.EnemyMouse{Mouse: m("occupant", 59, 80, 0)})
	if a := plannedDash(t, w, combatConfig(game.CombatHybrid)); a.Target != "" {
		t.Fatal(a)
	}
}

func TestDashProtectsBeyondWalkingRange(t *testing.T) {
	for _, hazard := range []string{"ball", "soft", "hatch", "teleport", "caution"} {
		w := attackLane(12)
		m := &w.Mice[0]
		m.HP, m.Pocket.Coins = 75, 1
		q := p{65, 80}
		switch hazard {
		case "ball":
			w.BallDangerHard[q] = 1
		case "soft":
			w.BallDangerSoft = map[p]bool{q: true}
		case "hatch", "teleport":
			w.TrapsKnown[q] = game.Trap{Type: hazard, ActiveAgainTurn: w.TurnNo}
		case "caution":
			w.TempTrapCaution = map[p]int{q: w.TurnNo - 5}
		}
		if a := plannedDash(t, w, combatConfig(game.CombatHybrid)); a.Target != "" {
			t.Fatal(hazard, a)
		}
	}
}

// Stress the attack branch separately from the changing-map benchmark.
// All seven attackers see the same seven rivals and must reserve distinct stops.
func BenchmarkFullTickDashSeven(b *testing.B) {
	for _, cargo := range []int{1, 4} {
		b.Run(fmt.Sprintf("coins%d", cargo), func(b *testing.B) {
			s := game.Snapshot{Size: &[2]int{911, 911}, RoundID: "fight", TurnNo: 200, EvacuationCells: []p{{455, 455}}}
			var seen []string
			for i := range 7 {
				own := m(fmt.Sprintf("a%d", i), 400, 452+i, cargo)
				own.Facing, own.Speed, own.Pocket.Cheese = game.Right, 8, 2
				seen = append(seen, own.ID)
				s.Mice = append(s.Mice, own)
			}
			for i := range 7 {
				victim := m(fmt.Sprintf("v%d", i), 410, 452+i, 2)
				victim.Facing, victim.Speed, victim.DashCooldown = game.Left, 8, 1
				s.Enemy = append(s.Enemy, game.EnemyMouse{Mouse: victim, SeenBy: seen, TeamID: "rival"})
			}
			for x := 387; x < 417; x++ {
				for y := 442; y < 469; y++ {
					s.Cells = append(s.Cells, p{x, y})
				}
			}
			cfg := combatConfig(game.CombatRingHunter)
			var tr world.Tracker
			var pl Planner
			now := time.Unix(1, 0)
			tr.Update(s, now, time.Time{}, cfg)
			pl.Decide(context.Background(), &tr.World, cfg)
			b.ResetTimer()
			count := 0
			for i := 0; i < b.N; i++ {
				s.TurnNo++
				now = now.Add(1500 * time.Millisecond)
				tr.UpdateTimed(s, now, time.Time{}, cfg, 10*time.Millisecond)
				d := pl.Decide(context.Background(), &tr.World, cfg)
				safe, notes := rules.ValidateAndSanitize(&tr.World, d)
				if len(notes) != 0 {
					b.Fatal(notes)
				}
				for _, a := range safe.Mice {
					if a.Target != "" {
						count++
					}
				}
			}
			if count != 7*b.N {
				b.Fatalf("got %d dashes over %d ticks", count, b.N)
			}
			b.ReportMetric(float64(count)/float64(b.N), "dashes/op")
		})
	}
}
