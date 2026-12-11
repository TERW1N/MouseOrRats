package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

func TestSnapshotEvacuationCellsFollowTeamVision(t *testing.T) {
	e := field(1)
	m := mouse(e, 0, point{30, 25}, game.Left)
	s := e.Snapshot(0)
	if len(s.EvacuationCells) == 0 || len(s.EvacuationCells) >= game.ExitSize*game.ExitSize {
		t.Fatal("expected partial view", s.EvacuationCells)
	}
	var visible []point
	for _, p := range s.Cells {
		if e.board.exit(p) {
			visible = append(visible, p)
		}
	}
	if !slices.Equal(s.EvacuationCells, visible) {
		t.Fatal("exit differs from visible floor", s.EvacuationCells, visible)
	}
	control := controlBot{}
	control.tracker.Update(s, virtualTime(1), virtualTime(901), game.DefaultConfig())
	if len(control.tracker.World.Confirmed) != 0 {
		t.Fatal("V1.1 used the new field")
	}
	m.Facing = game.Up
	hidden := e.Snapshot(0)
	raw, err := json.Marshal(wireArena(hidden))
	if err != nil || len(hidden.EvacuationCells) != 0 || bytes.Contains(raw, []byte("evacuationCells")) {
		t.Fatal("exit outside FoW appeared on the wire", hidden.EvacuationCells, err)
	}
	m.Facing = game.Left
	mouse(e, 1, point{30, 35}, game.Right)
	both := e.Snapshot(0)
	if len(both.EvacuationCells) != 25 || len(slices.Compact(slices.Clone(both.EvacuationCells))) != 25 {
		t.Fatal("overlapping views should expose each exit once", both.EvacuationCells)
	}
}

// Measure leaf-to-junction depth from carved floor along the live maze lattice.
func deadEndDepths(a *arena) []int {
	const pitch = 8
	neighbors := func(p point) []point {
		var next []point
		for _, dir := range game.Directions {
			q := p
			linked := true
			for range pitch {
				q = q.Add(dir.Delta())
				if !a.open(q) {
					linked = false
					break
				}
			}
			if linked {
				next = append(next, q)
			}
		}
		return next
	}
	var depths []int
	for y := a.center[1] % pitch; y < a.size; y += pitch {
		for x := a.center[0] % pitch; x < a.size; x += pitch {
			p := point{x, y}
			if !a.open(p) || sq(p.Sub(a.center)) > (a.radius-45)*(a.radius-45) {
				continue
			}
			opts := neighbors(p)
			if len(opts) != 1 {
				continue
			}
			prev, q := p, opts[0]
			depth := pitch
			for {
				v := neighbors(q)
				if len(v) != 2 {
					break
				}
				n := v[0]
				if n == prev {
					n = v[1]
				}
				prev, q = q, n
				depth += pitch
			}
			depths = append(depths, depth)
		}
	}
	return depths
}

func TestLiveProfileMeasuredDensityConnectivityAndDeadEnds(t *testing.T) {
	o := ProfileDefaults("live")
	o.Teams = 70
	if o.Diameter != 823 || o.Rules.BallDisarmTurns != 0 {
		t.Fatal(o)
	}
	for seed := int64(42); seed < 46; seed++ {
		o.Seed = seed
		e, err := NewEngine(o, 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		a := e.board
		for _, r := range a.rooms {
			for _, p := range r.cells {
				if a.dist[a.index(p)] <= 0 {
					t.Fatal("sealed spawn", seed, p)
				}
			}
		}
		inside := 0
		for i := range a.floor {
			if a.exit(a.pos(i)) && a.floor[i] && a.dist[i] == 0 {
				inside++
			}
		}
		if inside != 25 {
			t.Fatal("exit floor", inside)
		}
		if !slices.ContainsFunc(deadEndDepths(a), func(d int) bool { return d >= 20 && d <= 40 }) {
			t.Fatal("missing 20–40-cell dead ends", seed)
		}
		counts := [4]int{}
		for _, p := range a.supply[0] {
			v := a.loose[p]
			counts[0] += v.Cheese
			counts[1] += v.Coins
			switch a.traps[p].Type {
			case "hatch":
				counts[2]++
			case "teleport":
				counts[3]++
			}
		}
		for i, goal := range []float64{.0065, .005, .012, .0055} {
			n := float64(len(a.supply[0]))
			rate := float64(counts[i]) / n
			if math.Abs(rate-goal) > 4*math.Sqrt(goal*(1-goal)/n) {
				t.Fatal(seed, i, rate, goal)
			}
		}
		t.Logf("seed=%d richFloor=%d cheese=%d coins=%d hatch=%d teleport=%d", seed, len(a.supply[0]), counts[0], counts[1], counts[2], counts[3])
	}
}

func TestSimDoubleSweepAndRecallLimit(t *testing.T) {
	for _, cap := range []int{0, 1} {
		e := field(1)
		e.rules.BallDisarmTurns = 0
		u := mouse(e, 0, point{10, 10}, game.Up)
		u.Equipment.Cap = cap
		e.board.floor[e.board.index(point{13, 10})] = false
		e.board.balls = []ball{{point{10, 10}, game.Right, 0}}
		step(e)
		if u.HP != 25*cap || u.Equipment.Cap != 0 || len(e.teams[0].events) != 2 || e.board.balls[0].again > e.turn {
			t.Fatal(cap, u, e.teams[0].events)
		}
	}
	for _, n := range []int{2, 3} {
		e := field(1)
		for i := range n {
			mouse(e, i, point{10 + i, 10}, game.Up)
		}
		e.Step([]game.Command{{RoundID: e.roundID, TurnNo: 1, Recall: true}})
		if (e.teams[0].Losses.Recall == n) != (n == 2) || (e.teams[0].Invalid == 1) != (n == 3) {
			t.Fatal(n, e.teams[0].Stats)
		}
	}
}

func TestPairedStrategiesShareArenaAndOrderLogs(t *testing.T) {
	o := ProfileDefaults("live")
	o.Diameter, o.Teams = 151, 8
	cfg := []game.Config{game.DefaultConfig(), game.DefaultConfig()}
	o.Strategy = "v11"
	a, err := newMatch(o, cfg, nil, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.Strategy = "v12"
	b, err := newMatch(o, cfg, nil, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.engine.board, b.engine.board) || !reflect.DeepEqual(a.engine.units, b.engine.units) || a.bots[1].control != nil {
		t.Fatal("strategy changed board, spawn or second slot")
	}
	for i := range a.rivals {
		if a.rivals[i].rng.Uint64() != b.rivals[i].rng.Uint64() {
			t.Fatal("different rival stream", i)
		}
	}
	for _, tc := range []struct {
		m     *match
		order []string
	}{
		{a, []string{"arena", "move", "logs", "tick_summary"}}, {b, []string{"arena", "logs", "move", "tick_summary"}},
	} {
		e := tc.m.engine
		s := e.Snapshot(0)
		s.Moves = []game.MoveResult{{MouseID: s.Mice[0].ID, Reason: "trap", Position: &s.Mice[0].Position}}
		e.log(0, "was crushed by a rolling ball")
		bot := &tc.m.bots[0]
		d, notes, logs := bot.decide(context.Background(), e, 0, s)
		var buf bytes.Buffer
		if err := recordTurn(json.NewEncoder(&buf), s, d, notes, bot, &e.teams[0], logs); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(&buf)
		var order []string
		for dec.More() {
			var r record.Entry
			if err := dec.Decode(&r); err != nil {
				t.Fatal(err)
			}
			order = append(order, r.Kind)
		}
		if !slices.Equal(order, tc.order) {
			t.Fatal(order, tc.order)
		}
		if bot.control == nil && len(bot.tracker.World.TrapsKnown) != 0 || bot.control != nil && len(bot.control.tracker.World.TrapsKnown) != 1 {
			t.Fatal("tracker was not frozen")
		}
	}
}
