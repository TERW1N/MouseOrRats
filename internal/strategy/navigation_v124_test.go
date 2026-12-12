package strategy

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/runner"
)

type replayDecision func(*game.World, game.Config) game.TickDecision

func (f replayDecision) Decide(_ context.Context, w *game.World, cfg game.Config) game.TickDecision {
	return f(w, cfg)
}

func Test18525T491CourierBypassesSouth(t *testing.T) {
	f, err := os.Open("../../logs/18525-68941e_20261211T213732.362564000Z.jsonl")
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
	check := replayDecision(func(w *game.World, cfg game.Config) game.TickDecision {
		// Replay historical accepted commands and all planner history. A race
		// build on a busy machine should make the same decision as a fast one.
		d := pl.Decide(context.Background(), w, cfg)
		if w.TurnNo == 491 {
			if len(w.Mice) != 1 || w.Mice[0].Position != (p{192, 485}) || w.Mice[0].Pocket.Coins != 7 {
				t.Fatalf("wrong courier frame: %+v", w.Mice)
			}
			d, notes := rules.ValidateAndSanitize(w, d)
			if len(notes) != 0 || len(d.Mice) != 1 || d.Mice[0].ID != w.Mice[0].ID || len(d.Mice[0].Path) == 0 {
				t.Fatalf("no legal courier path: %v %v", d.Mice, notes)
			}
			path := d.Mice[0].Path
			t.Logf("T491 from %v with %d coins: %v", w.Mice[0].Position, w.Mice[0].Pocket.Coins, path)
			if path[0] != (p{192, 486}) {
				t.Fatalf("first step %v, want south to [192 486]", path[0])
			}
			stop()
		}
		return d
	})
	if err := runner.Replay(ctx, f, io.Discard, check, cfg.Value); !errors.Is(err, context.Canceled) {
		t.Fatalf("replay did not reach T491: %v", err)
	}
}

func TestDialWrapWithTrappedPinch(t *testing.T) {
	const y = 155
	q, start, goal := p{150, y}, p{60, y}, p{158, y}
	w := ground(0, 0, m("carrier", start[0], start[1], 7))
	w.Size = &[2]int{321, 321}
	w.Confirmed = []p{goal}
	// A walled corridor opens into ordinary fog through a single W ? W.
	// Its only route out must pay the 950 edge before crossing bucket 1024.
	for x := 59; x <= q[0]; x++ {
		for dy := -2; dy <= 2; dy++ {
			kind := game.Floor
			if x == 59 || x == q[0] || dy == -2 || dy == 2 {
				kind = game.Wall
			}
			w.SetCell(p{x, y + dy}, game.Cell{Kind: kind})
		}
	}
	w.SetCell(q, game.Cell{})
	for x := q[0] + 2; x <= goal[0]; x++ {
		w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		w.Visits[p{x, y}] = w.TurnNo // Only the confirmed goal seeds the reverse field.
	}
	var n FlatNav
	cfg := game.DefaultConfig()
	for pass := 0; pass < 4; pass++ {
		weight := int32(650)
		if pass%2 == 0 {
			w.TrapsKnown[q] = game.Trap{Type: "hatch"}
			weight = 950
		} else {
			delete(w.TrapsKnown, q)
		}
		side := q.Add(p{0, -1})
		w.SetCell(side, game.Cell{Kind: game.Floor})
		n.sync(w, cfg)
		w.SetCell(side, game.Cell{Kind: game.Wall})
		n.sync(w, cfg)
		for range 3 {
			n.refreshFog(n.index(q))
		}
		if n.baseCost(n.index(q)) != 650 || n.entryCost(n.index(q)) != weight {
			t.Fatalf("pass %d: pinch entry %d, want %d", pass, n.entryCost(n.index(q)), weight)
		}
		n.wave(context.Background(), w)
		for x := start[0]; x < q[0]; x++ {
			want := int32((goal[0]-x-2)*10+fogCost) + weight
			if got := n.distance(n.index(p{x, y})); got != want {
				t.Fatalf("pass %d, x=%d: distance %d, want %d", pass, x, got, want)
			}
		}
	}
}

func TestBypassWaypointChargesPinchedFog(t *testing.T) {
	mouse := m("carrier", 90, 80, 7)
	shadow, open := p{90, 79}, p{90, 81}
	w := ground(0, 0, mouse)
	w.Size = &[2]int{151, 151}
	w.SetCell(mouse.Position, game.Cell{Kind: game.Floor})
	for _, dx := range []int{-1, 1} {
		w.SetCell(shadow.Add(p{dx, 0}), game.Cell{Kind: game.Wall})
	}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	// Reverse distances exclude the cost of entering either endpoint.
	// Isolate this local decision from the global field and prefix scoring.
	n.settledThrough = 100
	n.dist[n.index(shadow)], n.dist[n.index(open)] = -41, -101
	d := dispatch{w: w, nav: &n, bypass: &localSearch{}}
	for _, relaxed := range []bool{false, true} {
		n.relaxedPinch = relaxed
		if goal, ok := d.bypassWaypoint(mouse); !ok || goal != open {
			t.Fatalf("relaxed %t: selected %v, want ordinary fog %v", relaxed, goal, open)
		}
	}
}
