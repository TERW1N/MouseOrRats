package strategy

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/runner"
)

func Test18529T596LeavesDeadEnd(t *testing.T) {
	f, err := os.Open("../../logs/18529-a773f4_20261211T231530.045902000Z.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg := game.ConfigFile{Path: "../../configs/bot.json"}
	if err := cfg.Reload(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var pl Planner
	var firstOpening p
	shadows := []p{{188, 650}, {191, 650}}
	check := replayDecision(func(w *game.World, cfg game.Config) game.TickDecision {
		d := pl.Decide(context.Background(), w, cfg)
		if w.TurnNo == 609 {
			if firstOpening == (p{}) || w.Grid[firstOpening].Kind != game.Floor {
				t.Fatal("later recorded vision did not confirm the chosen opening", firstOpening)
			}
			for _, q := range shadows {
				if w.Grid[q].Kind != game.Wall {
					t.Fatal("expected a subsequently observed wall", q)
				}
			}
			stop()
		}
		if w.TurnNo != 596 {
			return d
		}
		start := p{170, 651}
		if len(w.Mice) != 1 || !strings.HasPrefix(w.Mice[0].ID, "aba09c") || w.Mice[0].Position != start {
			t.Fatal("unexpected T596 arena", w.Mice)
		}
		n := &pl.nav
		for _, shadow := range shadows {
			i := n.index(shadow)
			if !n.isPinch(i) || n.distance(i) != unreachable || n.passable(i) {
				t.Fatalf("T596 shadow %v: kind %v, cost %d, distance %d", shadow, n.cellKind[i], n.cost[i], n.distance(i))
			}
		}
		clean, notes := rules.ValidateAndSanitize(w, d)
		if len(notes) != 0 || len(clean.Mice) != 1 || len(clean.Mice[0].Path) == 0 || n.relaxedPinch {
			t.Fatal("no legal strict path", clean.Mice, notes)
		}
		path := clean.Mice[0].Path
		before, after := n.distance(n.index(start)), n.distance(n.index(path[len(path)-1]))
		if path[0] != (p{169, 651}) || after >= before || before == unreachable {
			t.Fatalf("T596 returned toward the dead end: %v, costs %d → %d, goal %v", path, before, after, d.Goals)
		}
		// Follow the actual field to the first genuine opening in the
		// surveyed maze, counting the floor steps before it can use fog.
		steps, q := 0, start
		for w.Grid[q].Kind != game.Unknown && n.distance(n.index(q)) > 0 {
			next := q
			for _, dir := range game.Directions {
				v := q.Add(dir.Delta())
				i := n.index(v)
				if n.passable(i) && n.distance(i) == n.distance(n.index(q))-n.entryCost(i) {
					next = v
					break
				}
			}
			if next == q {
				t.Fatal("broken strict gradient", q)
			}
			steps++
			q = next
		}
		firstOpening = q
		t.Logf("T596 %v → %v; strict distance %d → %d, first frontier %v after %d steps", start, path, before, after, q, steps)
		return d
	})
	if err := runner.Replay(ctx, f, io.Discard, check, cfg.Value); !errors.Is(err, context.Canceled) {
		t.Fatalf("incomplete recorded regression: %v", err)
	}
}

func TestStrictPinchTakes163StepDetour(t *testing.T) {
	start, goal := p{170, 651}, p{195, 649}
	w := ground(0, 0, m("scout", start[0], start[1], 0))
	w.Size, w.Confirmed = &[2]int{823, 823}, []p{goal}
	// A 70 x 65 surveyed maze. The only known path runs around three
	// sides of the rectangle. Two unknown slits offer a cheaper shortcut.
	for x := 134; x <= 203; x++ {
		for y := 610; y <= 674; y++ {
			kind := game.Wall
			switch {
			case y == 651 && x >= 137 && x <= 191,
				y == 615 && x >= 137 && x <= 196,
				x == 137 && y >= 615 && y <= 651,
				x == 196 && y >= 615 && y <= 649:
				kind = game.Floor
			case x >= 184 && x < 196 && y >= 646 && y <= 649:
				kind = game.Unknown
			}
			w.SetCell(p{x, y}, game.Cell{Kind: kind})
		}
	}
	for _, q := range []p{{188, 650}, {191, 650}} {
		w.SetCell(q, game.Cell{})
	}
	w.SetCell(goal, game.Cell{Kind: game.ExitConfirmed})
	for _, q := range w.ArenaExitProbes() {
		w.Visits[q] = w.TurnNo // Only the confirmed landing is a source.
	}
	var pl Planner
	d := pl.Decide(context.Background(), w, game.DefaultConfig())
	n := &pl.nav
	if n.distance(n.index(start)) != 163*floorCost || n.relaxedPinch || n.continuations != 0 ||
		!n.isPinch(n.index(p{188, 650})) || !n.isPinch(n.index(p{191, 650})) ||
		len(d.Mice) != 1 || len(d.Mice[0].Path) == 0 || d.Mice[0].Path[0] != (p{169, 651}) {
		t.Fatal("abandoned the long open route", n.distance(n.index(start)), d.Mice)
	}
}

func TestClosedPocket12To13MatchesFullSync(t *testing.T) {
	w := ground(0, 0)
	w.Size = &[2]int{151, 151}
	pocket(w, 50, 70, 4, 3)
	door := p{54, 71}
	for _, q := range []p{{55, 71}, {54, 70}, {54, 72}} {
		w.SetCell(q, game.Cell{Kind: game.Wall})
	}
	trapped := p{50, 70}
	w.TrapsKnown[trapped] = game.Trap{Type: "hatch"}
	cfg := game.DefaultConfig()
	var n FlatNav
	n.sync(w, cfg)
	for x := 50; x <= 53; x++ {
		for y := 70; y <= 72; y++ {
			q := p{x, y}
			want := int32(pinchFlag | 650)
			if q == trapped {
				want += trapPenalty
			}
			if got := n.cost[n.index(q)]; got != want {
				t.Fatal("12-cell pocket", q, got, want)
			}
		}
	}
	w.SetCell(door, game.Cell{})
	n.sync(w, cfg)
	var full FlatNav
	full.sync(w, cfg)
	if !slices.Equal(n.cost, full.cost) || n.isPinch(n.index(trapped)) || n.entryCost(n.index(trapped)) != fogCost+trapPenalty {
		t.Fatal("13th cell left a stale bit or weight")
	}
	t.Logf("12 → 13: all %d cost words identical", len(n.cost))
}

func TestGrowingTwoEntrancePocketRefreshesDistantShadow(t *testing.T) {
	w := ground(0, 0)
	w.Size = &[2]int{151, 151}
	for x := 48; x <= 57; x++ {
		for y := 69; y <= 72; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Wall})
		}
	}
	for x := 49; x <= 55; x++ {
		w.SetCell(p{x, 70}, game.Cell{})
		if x != 51 && x != 55 {
			w.SetCell(p{x, 71}, game.Cell{})
		}
	}
	w.SetCell(p{48, 70}, game.Cell{Kind: game.Floor})
	w.SetCell(p{54, 72}, game.Cell{Kind: game.Floor})
	var n, full FlatNav
	cfg := game.DefaultConfig()
	n.sync(w, cfg)
	i := n.index(p{51, 70})
	if n.isPinch(i) {
		t.Fatal("two-entrance pocket classified as closed")
	}
	w.SetCell(p{56, 70}, game.Cell{})
	n.sync(w, cfg)
	full.sync(w, cfg)
	if !n.isPinch(i) || !slices.Equal(n.cost, full.cost) {
		t.Fatal("opening cell 13 missed the distant W ? W")
	}
}

// A known room opens into the unsurveyed maze through one isolated W ? W.
func pinchMap(size int) (*game.World, p, p) {
	c := size / 2
	gate, goal := p{c - size/5, c}, p{c, c}
	start := gate.Sub(p{1, 0})
	w := ground(0, 0, m("scout", start[0], start[1], 0))
	w.Size = &[2]int{size, size}
	w.Estimate = game.Estimate{Valid: true, Center: goal, Radius: float64(c)}
	w.Confirmed = []p{goal}
	w.MouseSpawn = make(map[string]game.SpawnState)
	for x := gate[0] - 7; x <= gate[0]; x++ {
		for y := gate[1] - 3; y <= gate[1]+3; y++ {
			kind := game.Floor
			if x == gate[0]-7 || x == gate[0] || y == gate[1]-3 || y == gate[1]+3 {
				kind = game.Wall
			}
			w.SetCell(p{x, y}, game.Cell{Kind: kind})
		}
	}
	w.SetCell(gate, game.Cell{})
	w.SetCell(goal, game.Cell{Kind: game.ExitConfirmed})
	return w, gate, goal
}

func TestPinchContinuationAndModeCache(t *testing.T) {
	w, gate, goal := pinchMap(151)
	n, cfg := new(FlatNav), game.DefaultConfig()
	start := w.Mice[0].Position
	w.TrapsKnown[gate] = game.Trap{Type: "hatch"}
	wave := func() { n.sync(w, cfg); n.wave(context.Background(), w) }
	wave()
	dist := n.distance(n.index(start))
	if !n.relaxedPinch || !n.cachedKey.relaxedPinch || n.entryCost(n.index(gate)) != 950 ||
		dist == unreachable || dist != n.distance(n.index(gate))+950 || n.gen != 1 || n.continuations != 1 {
		t.Fatalf("trapped gate: distance %d, strict %d, continuations %d", dist, n.gen, n.continuations)
	}
	w.Mice[0].Position = goal
	wave()
	if n.relaxedPinch || n.cachedKey.relaxedPinch || n.distance(n.index(start)) != unreachable {
		t.Fatal("stale relaxed mode after moving to the goal component")
	}
	w.Mice[0].Position = start
	wave()
	if !n.relaxedPinch || n.distance(n.index(start)) != dist || n.gen != 1 || n.continuations != 1 {
		t.Fatal("mode change repeated a wave")
	}
	delete(w.TrapsKnown, gate)
	wave()
	if n.entryCost(n.index(gate)) != 650 || n.distance(n.index(start)) != dist-300 {
		t.Fatal("untrapped gate", n.distance(n.index(start)))
	}
	var pl Planner
	w.Mice[0].Speed = 5
	// This fixture reveals only walked cells, so outside the room the
	// known-prefix planner can discover just one new floor per turn.
	for range start.Dist(goal) + 2 {
		d := pl.Decide(context.Background(), w, cfg)
		clean, notes := rules.ValidateAndSanitize(w, d)
		if len(notes) != 0 || len(clean.Mice) != 1 || len(clean.Mice[0].Path) == 0 {
			t.Fatalf("failed to exit via gate: %v %v", clean, notes)
		}
		path := clean.Mice[0].Path
		if w.Mice[0].Position == start && (!pl.nav.relaxedPinch || !slices.Contains(path, gate)) {
			t.Fatalf("planner missed the only passage: %v", path)
		}
		w.Mice[0].Position = path[len(path)-1]
		if w.Mice[0].Position == goal {
			t.Logf("goal reached, trapped and clear maps each took one strict wave and one continuation; mode switches added zero passes")
			return
		}
		for _, q := range path {
			w.SetCell(q, game.Cell{Kind: game.Floor})
			w.Visits[q] = w.TurnNo
		}
		w.TurnNo++
	}
	t.Fatal("mouse did not reach the exit", w.Mice[0].Position)
}

func TestPinchFallbackEligibilityAndNegativeCache(t *testing.T) {
	for _, which := range []string{"inside", "unknown on spawn", "dead", "sealed"} {
		t.Run(which, func(t *testing.T) {
			w, _, _ := pinchMap(151)
			m := &w.Mice[0]
			switch which {
			case "inside":
				w.MouseSpawn[m.ID] = game.SpawnInside
			case "unknown on spawn":
				w.SetCell(m.Position, game.Cell{Kind: game.Spawn, SpawnGroup: 1})
			case "dead":
				m.HP = 0
			case "sealed":
				m.Position = p{96, 70}
				pocket(w, 96, 70, 2, 1)
				w.SetCell(m.Position, game.Cell{Kind: game.Floor})
				w.SetCell(p{97, 70}, game.Cell{Kind: game.Floor})
			}
			var n FlatNav
			for turn := range 6 {
				if which == "sealed" {
					m.Position[0] = 96 + turn%2
				}
				n.sync(w, game.DefaultConfig())
				n.wave(context.Background(), w)
				w.TurnNo++
			}
			wantProbes := uint64(0)
			if which == "sealed" {
				wantProbes = 1
			}
			if n.relaxedPinch || n.continuations != 0 || n.gen != 1 || n.probes != wantProbes {
				t.Fatalf("strict %d, continuations %d, connectivity probes %d", n.gen, n.continuations, n.probes)
			}
			t.Logf("6 turns: strict %d, continuations %d, connectivity probes %d", n.gen, n.continuations, n.probes)
			if which == "sealed" {
				m.Position = p{44, 75} // Move into the compartment next to the gate.
				n.wave(context.Background(), w)
				if !n.relaxedPinch || n.gen != 1 || n.continuations != 1 || n.probes != 2 {
					t.Fatal("negative cache hid a different component")
				}
			}
		})
	}
}

func TestDeadlineFallbackChecksFreshPinchBeforeSync(t *testing.T) {
	w, gate, _ := pinchMap(151)
	var pl Planner
	cfg := game.DefaultConfig()
	m := w.Mice[0]
	for _, dir := range game.Directions {
		q := m.Position.Add(dir.Delta())
		if q != gate {
			w.BallDangerHard[q] = 2
		}
	}
	// Neither an empty field, nor a cached relaxed field, is a proof
	// that the currently eligible mice still require a speculative step.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	check := func() {
		t.Helper()
		d := pl.Decide(ctx, w, cfg)
		if len(d.Mice) != 1 || len(d.Mice[0].Path) != 0 {
			t.Fatal("deadline fallback crossed a strict shadow", d.Mice)
		}
	}
	check()
	pl.nav.sync(w, cfg)
	pl.nav.wave(context.Background(), w)
	if !pl.nav.relaxedPinch {
		t.Fatal("fixture did not relax")
	}
	w.MouseSpawn[m.ID] = game.SpawnInside
	check()
	w.SetCell(gate.Add(p{0, 1}), game.Cell{Kind: game.Floor})
	if d := pl.Decide(ctx, w, cfg); len(d.Mice[0].Path) != 1 || d.Mice[0].Path[0] != gate {
		t.Fatal("stale pinch survived the wall opening", d.Mice)
	}
}

func BenchmarkPinchFallback911(b *testing.B) {
	const size = 911
	center, gate := p{455, 455}, p{390, 455}
	w := ground(0, 0, m("west", 140, 455, 1), m("northwest", 280, 260, 1),
		m("east", 700, 455, 2), m("north", 520, 180, 0), m("south", 490, 740, 2))
	w.Size, w.Confirmed = &[2]int{size, size}, []p{center}
	w.Estimate = game.Estimate{Valid: true, Center: center, Radius: 455}
	// Cut the entire navigable disk in two. The strict wave must drain
	// the eastern half; its continuation must traverse the western half.
	for y := range size {
		w.SetCell(p{gate[0], y}, game.Cell{Kind: game.Wall})
	}
	w.SetCell(gate, game.Cell{})
	w.SetCell(center, game.Cell{Kind: game.ExitConfirmed})
	for _, m := range w.Mice {
		for x := -5; x <= 5; x++ {
			for y := -5; y <= 5; y++ {
				w.SetCell(m.Position.Add(p{x, y}), game.Cell{Kind: game.Floor})
			}
		}
	}
	var pl Planner
	cfg := game.DefaultConfig()
	pl.nav.sync(w, cfg)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Force a new field, including the full large strict component, on
		// every turn, while retaining exactly one route across its boundary.
		w.MarkNavDirty(gate)
		w.TurnNo++
		d := pl.Decide(context.Background(), w, cfg)
		if !pl.nav.relaxedPinch || len(d.Mice) != 5 || len(d.Mice[0].Path) == 0 {
			b.Fatal("fallback not exercised")
		}
	}
	b.StopTimer()
	n := &pl.nav
	if uint64(n.gen) != uint64(b.N) || n.continuations != uint64(b.N) || n.waveVisits > uint64(911*911)*uint64(b.N) {
		b.Fatal("revisited the strict field", n.gen, n.continuations, n.waveVisits)
	}
	b.ReportMetric(float64(n.gen)/float64(b.N), "strict/op")
	b.ReportMetric(float64(n.continuations)/float64(b.N), "continuations/op")
	b.ReportMetric(float64(n.probes)/float64(b.N), "probes/op")
	b.ReportMetric(float64(n.waveVisits)/float64(b.N), "dial-cells/op")
	b.ReportMetric(float64(n.probeVisits)/float64(b.N), "probe-cells/op")
}
