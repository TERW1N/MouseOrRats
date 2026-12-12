package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func field(teams int) *Engine {
	a := newArena(61)
	for i := range a.floor {
		a.floor[i] = a.inside(a.pos(i))
	}
	return newEngine(a, 42, 900, teamNames(teams, teams), teams, DefaultRules())
}
func mouse(e *Engine, i int, p point, f game.Dir) *unit {
	u := &e.units[i]
	*u = unit{Mouse: game.Mouse{ID: fmt.Sprintf("mouse-%d", i), Position: p, HP: 100, Speed: 5, Facing: f}, live: true, team: i / squad}
	e.ids[u.ID] = i
	e.occ[p] = i
	e.teams[u.team].start = 1
	return u
}
func step(e *Engine, actions ...game.MouseAction) {
	c := make([]game.Command, len(e.teams))
	for i := range c {
		c[i] = game.Command{RoundID: e.roundID, TurnNo: e.turn}
	}
	for _, a := range actions {
		team := e.units[e.ids[a.ID]].team
		c[team].Mice = append(c[team].Mice, a)
	}
	e.Step(c)
}
func move(u *unit, path ...point) game.MouseAction { return game.MouseAction{ID: u.ID, Path: path} }
func attack(u, v *unit, path ...point) game.MouseAction {
	return game.MouseAction{ID: u.ID, Target: v.ID, Path: append(path, v.Position)}
}

func TestEndpointConflicts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		from  []point
		paths [][]point
		want  []point
	}{
		{"cascade", []point{{8, 10}, {9, 10}, {10, 10}}, [][]point{{{9, 10}}, {{10, 10}}, nil}, []point{{8, 10}, {9, 10}, {10, 10}}},
		{"cross_through", []point{{8, 10}, {9, 10}}, [][]point{{{9, 10}}, {{8, 10}}}, []point{{9, 10}, {8, 10}}},
		{"unique_shortest", []point{{8, 10}, {11, 10}}, [][]point{{{9, 10}}, {{10, 10}, {9, 10}}}, []point{{9, 10}, {10, 10}}},
		{"tied_minimum_all_shorten", []point{{8, 10}, {10, 10}, {9, 12}}, [][]point{{{9, 10}}, {{9, 10}}, {{9, 11}, {9, 10}}}, []point{{8, 10}, {10, 10}, {9, 11}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := field(1)
			var actions []game.MouseAction
			for i, p := range tc.from {
				u := mouse(e, i, p, game.Up)
				actions = append(actions, move(u, tc.paths[i]...))
			}
			step(e, actions...)
			for i, q := range tc.want {
				if e.units[i].Position != q {
					t.Fatalf("mouse %d at %v, want %v", i, e.units[i].Position, q)
				}
			}
		})
	}
}

func TestStationaryTraps(t *testing.T) {
	for _, dash := range []bool{false, true} {
		t.Run(fmt.Sprintf("collision_dash_%t", dash), func(t *testing.T) {
			e := field(3)
			p := point{10, 10}
			a := mouse(e, 0, point{9, 10}, game.Down)
			b := mouse(e, 5, point{10, 9}, game.Right)
			ta := mouse(e, 10, point{10, 11}, game.Up)
			tb := mouse(e, 11, point{11, 10}, game.Up)
			e.board.traps[p] = game.Trap{Type: "hatch"}
			if dash {
				step(e, attack(a, ta, p), attack(b, tb, p))
			} else {
				step(e, move(a, p), move(b, p))
			}
			if e.board.traps[p].ActiveAgainTurn != 0 || a.HP != 100 || b.HP != 100 || a.Position == p || b.Position == p || e.teams[0].moves[0].Reason != "collision" {
				t.Fatal(a, b, e.board.traps[p], e.teams[0].moves)
			}
		})
	}
	t.Run("N_plus_6", func(t *testing.T) {
		e := field(1)
		u := mouse(e, 0, point{9, 10}, game.Up)
		p := point{10, 10}
		e.board.traps[p] = game.Trap{Type: "hatch"}
		step(e, move(u, p, point{11, 10}))
		if u.Position != p || u.HP != 50 || e.board.traps[p].ActiveAgainTurn != 7 {
			t.Fatal(u, e.board.traps[p])
		}
		for range 5 {
			step(e)
			if u.HP != 50 {
				t.Fatal("early reactivation", e.turn)
			}
		}
		step(e)
		if u.live || e.teams[0].Losses.Hatch != 1 {
			t.Fatal(u, e.teams[0])
		}
	})
	t.Run("teleport_with_cap", func(t *testing.T) {
		e := field(1)
		u := mouse(e, 0, point{9, 10}, game.Right)
		u.Equipment.Cap = 1
		p := point{10, 10}
		e.board.traps[p] = game.Trap{Type: "teleport"}
		e.rules.OmitStaticTrapEvents = false
		step(e, move(u, p))
		if u.Position == p || sq(u.Position.Sub(p)) > 100 || u.HP != 100 || u.Equipment.Cap != 1 || len(e.teams[0].events) != 1 || e.teams[0].events[0].Position != p {
			t.Fatal(u, e.teams[0].events)
		}
	})
}
func TestSpawnAndHealing(t *testing.T) {
	t.Run("grace_and_exit", func(t *testing.T) {
		e := field(1)
		p := point{10, 10}
		u := mouse(e, 0, p, game.Up)
		e.board.group[e.board.index(p)] = 1
		for range 10 {
			step(e)
		}
		if u.HP != 100 {
			t.Fatal(u)
		}
		step(e, move(u, point{11, 10}))
		if u.HP != 90 || u.ImmunityTurns != 5 {
			t.Fatal(u)
		}
		step(e, move(u, p))
		if u.Position == p || e.teams[0].moves[0].Reason != "spawn" || u.ImmunityTurns != 4 {
			t.Fatal(u, e.teams[0].moves)
		}
	})
	for _, tc := range []struct{ hp, cheese, wantHP, wantCheese int }{{100, 2, 100, 2}, {90, 2, 100, 0}, {20, 1, 70, 0}} {
		t.Run(fmt.Sprintf("heal_%d", tc.hp), func(t *testing.T) {
			e := field(1)
			u := mouse(e, 0, point{10, 10}, game.Up)
			u.HP = tc.hp
			u.Pocket.Cheese = tc.cheese
			step(e, game.MouseAction{ID: u.ID, Heal: tc.cheese})
			if u.HP != tc.wantHP || u.Pocket.Cheese != tc.wantCheese {
				t.Fatal(u)
			}
		})
	}
}
func TestDashStrikes(t *testing.T) {
	for _, tc := range []struct {
		name                string
		f                   game.Dir
		armor, immune, want int
	}{
		{"back", game.Right, 0, 0, 50}, {"side", game.Up, 0, 0, 70}, {"front", game.Left, 0, 0, 80}, {"armor", game.Right, 1, 0, 100}, {"immunity", game.Right, 1, 2, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := field(2)
			a := mouse(e, 0, point{9, 10}, game.Right)
			v := mouse(e, 5, point{11, 10}, tc.f)
			a.ImmunityTurns = 4
			v.Equipment.Armor = tc.armor
			v.ImmunityTurns = tc.immune
			step(e, attack(a, v, point{10, 10}))
			if v.HP != tc.want || a.ImmunityTurns != 0 || a.DashCooldown != 3 || v.Equipment.Armor != min(tc.armor, tc.immune) {
				t.Fatal(a, v)
			}
			for range 3 {
				step(e)
			}
			if a.DashCooldown != 0 {
				t.Fatal("dash not ready at N+4")
			}
		})
	}
	for _, hits := range []bool{false, true} {
		t.Run(fmt.Sprintf("moving_target_%t", hits), func(t *testing.T) {
			e := field(2)
			e.rules.DashHitsDashedTarget = hits
			a := mouse(e, 0, point{9, 10}, game.Right)
			v := mouse(e, 5, point{12, 10}, game.Left)
			// Both attack the original cell. Their distinct dash endpoints cross.
			step(e, attack(a, v, point{10, 10}, point{11, 10}), attack(v, a, point{11, 10}, point{10, 10}))
			want := 100
			if hits {
				want = 80
			}
			if v.Position != (point{10, 10}) || a.HP != want || v.HP != want {
				t.Fatal(a, v)
			}
		})
	}
	t.Run("turn_before_hit", func(t *testing.T) {
		e := field(2)
		a := mouse(e, 0, point{9, 10}, game.Right)
		v := mouse(e, 5, point{10, 10}, game.Right)
		step(e, attack(a, v), game.MouseAction{ID: v.ID, Facing: game.Left})
		if v.HP != 80 {
			t.Fatal(v)
		}
	})
	t.Run("interrupted_boost_is_paid", func(t *testing.T) {
		e := field(2)
		a := mouse(e, 0, point{9, 10}, game.Right)
		v := mouse(e, 5, point{12, 10}, game.Right)
		a.Pocket.Cheese = 1
		a.ImmunityTurns = 3
		p := point{10, 10}
		e.board.traps[p] = game.Trap{Type: "hatch"}
		cmd := attack(a, v, p, point{11, 10})
		cmd.Boost = true
		step(e, cmd)
		if a.Position != p || a.HP != 50 || a.Pocket.Cheese != 0 || a.DashCooldown != 3 || a.ImmunityTurns != 0 || v.HP != 100 {
			t.Fatal(a, v)
		}
	})
	for _, tc := range []struct {
		name                 string
		steps, boots, cheese int
		boost, valid         bool
	}{{"base_limit", 8, 0, 0, false, true}, {"too_far", 9, 0, 0, false, false}, {"boots_boost", 13, 1, 1, true, true}, {"unpaid_boost", 8, 0, 0, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			e := field(2)
			a := mouse(e, 0, point{10, 10}, game.Right)
			v := mouse(e, 5, point{11 + tc.steps, 10}, game.Right)
			a.Equipment.Boots = tc.boots
			a.Pocket.Cheese = tc.cheese
			var path []point
			for k := 1; k <= tc.steps; k++ {
				path = append(path, point{10 + k, 10})
			}
			cmd := attack(a, v, path...)
			cmd.Boost = tc.boost
			step(e, cmd)
			if (v.HP == 50) != tc.valid || (e.teams[0].Invalid == 0) != tc.valid {
				t.Fatal(a, v, e.teams[0].moves)
			}
		})
	}
	t.Run("personal_sight", func(t *testing.T) {
		e := field(2)
		a := mouse(e, 0, point{9, 10}, game.Right)
		mouse(e, 1, point{10, 10}, game.Right)
		v := mouse(e, 5, point{12, 10}, game.Right)
		step(e, attack(a, v, point{10, 10}, point{11, 10}))
		if v.HP != 100 || e.teams[0].Invalid != 1 {
			t.Fatal(v, e.teams[0])
		}
	})
	t.Run("mutual_kill", func(t *testing.T) {
		e := field(2)
		a := mouse(e, 0, point{10, 10}, game.Right)
		b := mouse(e, 5, point{11, 10}, game.Left)
		a.HP, b.HP = 20, 20
		step(e, attack(a, b), attack(b, a))
		if a.live || b.live || e.teams[0].Kills != 1 || e.teams[1].Kills != 1 {
			t.Fatal(a, b, e.teams)
		}
	})
	for _, armor := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict_max_after_armor_%t", armor), func(t *testing.T) {
			e := field(3)
			a := mouse(e, 0, point{9, 10}, game.Right)
			b := mouse(e, 5, point{11, 10}, game.Left)
			v := mouse(e, 10, point{10, 10}, game.Up)
			v.HP = 30
			v.Pocket.Coins = 3
			if armor {
				v.Equipment.Armor = 1
			}
			step(e, attack(a, v), attack(b, v))
			want := 0
			if armor {
				want = 1
			}
			if v.live || e.teams[0].Kills != 0 || e.teams[1].Kills != want || e.board.bags[v.Position][0].Coins != 3 {
				t.Fatal(e.teams)
			}
		})
	}
}
func TestRollingBalls(t *testing.T) {
	for _, tc := range []struct {
		name        string
		start, ball point
		path        []point
		cap         int
		stationary  bool
		hp          int
	}{
		{"opposite_edge", point{12, 10}, point{11, 10}, []point{{11, 10}}, 0, true, 25},
		{"different_substeps", point{15, 9}, point{10, 10}, []point{{15, 10}, {15, 11}}, 0, true, 25},
		{"stationary_on", point{15, 10}, point{10, 10}, nil, 0, true, 25},
		{"stationary_off", point{15, 10}, point{10, 10}, nil, 0, false, 100},
		{"cap", point{15, 10}, point{10, 10}, nil, 1, true, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := field(1)
			e.rules.BallHitsStationary = tc.stationary
			u := mouse(e, 0, tc.start, game.Down)
			u.Equipment.Cap = tc.cap
			e.board.balls = []ball{{tc.ball, game.Right, 0}}
			step(e, move(u, tc.path...))
			b := e.board.balls[0]
			if u.HP != tc.hp || u.Equipment.Cap != 0 || b.pos != tc.ball.Add(point{6, 0}) {
				t.Fatal(u, b)
			}
			if tc.stationary && (b.again != 7 || len(e.teams[0].events) != 1) {
				t.Fatal(b, e.teams[0].events)
			}
			if tc.stationary {
				step(e)
				if e.board.balls[0].pos != b.pos {
					t.Fatal("inactive ball moved")
				}
			}
		})
	}
	t.Run("bounce", func(t *testing.T) {
		e := field(1)
		e.board.floor[e.board.index(point{13, 10})] = false
		b := ball{point{10, 10}, game.Right, 0}
		p, d := e.board.ballPath(b)
		want := [7]point{{10, 10}, {11, 10}, {12, 10}, {11, 10}, {10, 10}, {9, 10}, {8, 10}}
		if p != want || d != game.Left {
			t.Fatal(p, d)
		}
	})
}
func TestScoringAndRespawn(t *testing.T) {
	t.Run("two_exits_then_penalty", func(t *testing.T) {
		e := field(1)
		a := mouse(e, 0, point{27, 29}, game.Right)
		b := mouse(e, 1, point{27, 30}, game.Right)
		a.Pocket.Coins = 2
		b.Pocket.Coins = 1
		e.teams[0].tripLoss = 3
		e.teams[0].Score = 58
		step(e, move(a, point{28, 29}), move(b, point{28, 30}))
		if e.teams[0].Score != 103 || e.teams[0].DeliveredCoins != 3 || e.teams[0].Evacuated != 2 || e.teams[0].Trips != 1 {
			t.Fatal(e.teams[0])
		}
	})
	t.Run("turn_900_existing_losses_only", func(t *testing.T) {
		e := field(1)
		u := mouse(e, 0, point{10, 10}, game.Left)
		u.Pocket.Coins = 4
		e.turn = 900
		t0 := &e.teams[0]
		t0.Score = 105
		t0.tripLoss = 3
		step(e)
		step(e)
		if t0.Score != 103 || !u.live || t0.Trips != 0 || t0.lost() != 0 || u.Pocket.Coins != 0 {
			t.Fatal(t0, u)
		}
	})
	t.Run("recall_wait_five_full_turns", func(t *testing.T) {
		e := field(1)
		u := mouse(e, 0, point{10, 10}, game.Down)
		u.Pocket.Coins = 3
		e.board.rooms = []room{{cells: [6]point{{7, 23}, {8, 23}, {9, 23}, {7, 24}, {8, 24}, {9, 24}}}}
		e.Step([]game.Command{{RoundID: e.roundID, TurnNo: 1, Recall: true}})
		if e.teams[0].Losses.Recall != 1 || len(e.board.bags) != 0 {
			t.Fatal(e.teams[0])
		}
		for range 5 {
			if len(e.Snapshot(0).Mice) != 0 {
				t.Fatal("early respawn", e.turn)
			}
			step(e)
		}
		if e.turn != 7 || len(e.Snapshot(0).Mice) != 5 || e.teams[0].start != 7 {
			t.Fatal(e.turn, e.teams[0])
		}
	})
	t.Run("recall_uses_start_count", func(t *testing.T) {
		e := field(1)
		for i := range 4 {
			mouse(e, i, point{10 + i, 10}, game.Up)
		}
		e.units[0].HP = 50
		e.board.traps[e.units[0].Position] = game.Trap{Type: "hatch"}
		e.Step([]game.Command{{RoundID: e.roundID, TurnNo: 1, Recall: true}})
		if len(e.Snapshot(0).Mice) != 3 || e.teams[0].Losses.Recall != 0 {
			t.Fatal(e.teams[0])
		}
	})
}
func TestBagsAndSnapshot(t *testing.T) {
	e := field(2)
	p := point{10, 10}
	a := mouse(e, 0, point{9, 10}, game.Right)
	a.Pocket.Coins = 4
	mouse(e, 5, point{10, 12}, game.Up)
	full := bag{owner: 1, Inventory: game.Inventory{Pocket: game.Pocket{Coins: 5, Cheese: 7}, Equipment: game.Equipment{Boots: 1, Belt: 1, Armor: 1, Cap: 1}}}
	e.board.bags[p] = []bag{full}
	e.board.loose[point{11, 10}] = game.Inventory{Pocket: game.Pocket{Coins: 1, Cheese: 1}}
	s := e.Snapshot(0)
	if s.MapSize() != [2]int{e.board.size, e.board.size} || len(s.Bags) != 1 || s.Bags[0] != (game.LootBag{Position: p}) {
		t.Fatal(s.Bags)
	}
	if owned := e.Snapshot(1).Bags; len(owned) != 1 || owned[0].Coins != 5 || owned[0].Cap != 1 {
		t.Fatal(owned)
	}
	raw, err := json.Marshal(wireArena(s))
	if err != nil {
		t.Fatal(err)
	}
	var again game.Snapshot
	if err = json.Unmarshal(raw, &again); err != nil || !reflect.DeepEqual(s, again) || !strings.Contains(string(raw), `"coins":[[11,10]]`) || !strings.Contains(string(raw), `"cheese":[[11,10]]`) {
		t.Fatal(string(raw), err)
	}
	e.rules.PartialBagPickup = false
	step(e, move(a, p))
	if e.board.bags[p][0] != full || a.Pocket.Coins != 4 {
		t.Fatal(a)
	}
	e.rules.PartialBagPickup = true
	step(e)
	if a.Pocket.Coins != 7 || a.Pocket.Cheese != 4 || a.Equipment != full.Equipment || a.Speed != 7 || e.board.bags[p][0].Coins != 2 || e.board.bags[p][0].Cheese != 3 {
		t.Fatal(a, e.board.bags[p])
	}
	a.Pocket = game.Pocket{}
	step(e)
	if len(e.board.bags[p]) != 0 || a.Pocket.Coins != 2 || a.Pocket.Cheese != 3 {
		t.Fatal(a, e.board.bags[p])
	}
}
func TestPickupOnlyEndpoint(t *testing.T) {
	e := field(1)
	u := mouse(e, 0, point{8, 10}, game.Right)
	p, q := point{9, 10}, point{10, 10}
	e.board.loose[p] = game.Inventory{Pocket: game.Pocket{Coins: 1}}
	e.board.loose[q] = game.Inventory{Pocket: game.Pocket{Cheese: 1}}
	step(e, move(u, p, q))
	if u.Pocket.Coins != 0 || u.Pocket.Cheese != 1 || e.board.loose[p].Coins != 1 {
		t.Fatal(u)
	}
}
func TestHiddenTeleportFromRollingLogs(t *testing.T) {
	e := field(1)
	u := mouse(e, 0, point{9, 10}, game.Right)
	p := point{10, 10}
	b := bot{cfg: boardConfig(game.DefaultConfig(), 61)}
	s := e.Snapshot(0)
	b.tracker.Update(s, virtualTime(1), virtualTime(901), b.cfg)
	cmd := game.Command{RoundID: e.roundID, TurnNo: 1, Mice: []game.MouseAction{move(u, p)}}
	b.tracker.Remember(cmd)
	e.board.traps[p] = game.Trap{Type: "teleport"}
	for i := range 55 {
		e.log(0, "entry %d", i)
	}
	e.Step([]game.Command{cmd})
	s = e.Snapshot(0)
	if len(s.TrapEvents) != 0 || len(e.teams[0].logs) != 50 || slices.ContainsFunc(e.teams[0].logs, func(l api.LogMessage) bool { return strings.HasSuffix(l.Message, "entry 0") }) {
		t.Fatal("rolling log or hidden event mismatch")
	}
	_, _, asked := b.decide(context.Background(), e, 0, s)
	if !asked || b.tracker.World.TrapsKnown[p] != (game.Trap{Type: "teleport", ActiveAgainTurn: 6}) {
		t.Fatal(asked, b.tracker.World.TrapsKnown)
	}
}

func TestWallAndInvalidRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		path         []point
		end          point
		facing       game.Dir
	}{
		{"wall", "wall", []point{{11, 10}, {12, 10}, {13, 10}}, point{11, 10}, game.Right},
		{"nonadjacent", "invalid", []point{{11, 10}, {12, 11}}, point{10, 10}, game.Up},
		{"too_long", "invalid", []point{{11, 10}, {12, 10}, {13, 10}, {14, 10}, {15, 10}, {16, 10}}, point{10, 10}, game.Up},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := field(1)
			u := mouse(e, 0, point{10, 10}, game.Up)
			e.board.floor[e.board.index(point{12, 10})] = false
			step(e, move(u, tc.path...))
			if (e.teams[0].WallStops == 1) != (tc.reason == "wall") || e.teams[0].moves[0].Reason != tc.reason || u.Position != tc.end || u.Facing != tc.facing {
				t.Fatal(u, e.teams[0].moves)
			}
		})
	}
}

func TestGroundPickupWithBagBelt(t *testing.T) {
	e := field(1)
	p := point{12, 10}
	u := mouse(e, 0, p, game.Up)
	u.Pocket = game.Pocket{Coins: 5, Cheese: 2}
	e.board.loose[p] = game.Inventory{Pocket: game.Pocket{Coins: 1, Cheese: 1}}
	e.board.bags[p] = []bag{{Inventory: game.Inventory{Equipment: game.Equipment{Belt: 1}}, owner: -1}}
	step(e)
	if u.Equipment.Belt != 1 || u.Pocket != (game.Pocket{Coins: 6, Cheese: 3}) || len(e.board.bags[p]) != 0 || e.board.loose[p] != (game.Inventory{}) {
		t.Fatal(u, e.board.loose[p], e.board.bags[p])
	}
}
