package strategy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func pelotonBend(hp, coins int) (*game.World, game.Config, []p) {
	courier, leader := m("courier", 10, 10, coins), m("scout", 17, 10, 0)
	courier.HP, courier.Speed, leader.Speed = hp, 8, 8
	w := ground(101, 21, courier, leader)
	w.Size = &[2]int{101, 21}
	// Six steps straight across fresh floor, eight along the verified bend.
	path := []p{{10, 9}, {11, 9}, {12, 9}, {13, 9}, {13, 10}, {14, 10}, {15, 10}, {16, 10}}
	w.OwnSafe = map[p]bool{courier.Position: true}
	for _, q := range path {
		w.OwnSafe[q] = true
	}
	cfg := game.DefaultConfig()
	cfg.CombatMode, cfg.EnablePelotonFix, cfg.EnableDualScout = game.CombatHybrid, true, false
	return w, cfg, path
}

func TestPelotonWoundedCourierPrefersOwnSafe(t *testing.T) {
	for _, tc := range []struct{ hp, coins int }{{50, 0}, {100, 4}, {50, 4}} {
		w, cfg, want := pelotonBend(tc.hp, tc.coins)
		w.OwnSafe[w.Mice[1].Position] = true
		d := plan(t, w, cfg)
		if len(d.Mice) != 2 || !slices.Equal(d.Mice[0].Path, want) {
			t.Fatalf("%+v: expected cleared detour %v, got %v goals %v", tc, want, d.Mice, d.Goals)
		}
	}
}

func TestPelotonAllWoundedNoDeadlock(t *testing.T) {
	var mice []game.Mouse
	for i := 0; i < 7; i++ {
		mouse := m(fmt.Sprintf("m%d", i), 10, 7+i, 0)
		mouse.HP, mouse.Speed = 50, 8
		mice = append(mice, mouse)
	}
	w := ground(101, 21, mice...)
	w.Size = &[2]int{101, 21}
	cfg := game.DefaultConfig()
	cfg.EnablePelotonFix, cfg.CombatMode = true, game.CombatHybrid
	d := plan(t, w, cfg)
	if d.Recall || len(d.Mice) != len(mice) {
		t.Fatal(d)
	}
	for i, a := range d.Mice {
		if a.Landing(mice[i].Position) == mice[i].Position {
			t.Fatal("stationary without a scout", a, d.Goals)
		}
	}
}

func TestPelotonIncompleteScoutTrail(t *testing.T) {
	for _, known := range []bool{true, false} {
		testPelotonIncompleteScoutTrail(t, known)
	}
}

func testPelotonIncompleteScoutTrail(t *testing.T, known bool) {
	t.Helper()
	w, cfg, want := pelotonBend(50, 4)
	// The scout survived the hatch. A fresh incomplete walk may have no
	// entries in the tracker's persistent OwnSafe map.
	leader := w.Mice[1]
	path := []p{{14, 10}, {15, 10}, {16, 10}, {17, 10}, {18, 10}, {19, 10}, {20, 10}, {21, 10}}
	if !known {
		for _, q := range path[:3] {
			delete(w.OwnSafe, q)
		}
	}
	before := maps.Clone(w.OwnSafe)
	w.LastAccepted = game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo - 1, Mice: []game.MouseAction{{ID: leader.ID, Path: path}}}
	alive := true
	w.Moves = []game.MoveResult{{MouseID: leader.ID, Action: "move", Reason: "trap", Alive: &alive, Steps: 4, Requested: 8, Position: &leader.Position}}
	w.TrapsKnown[leader.Position] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 4}
	d := plan(t, w, cfg)
	if !maps.Equal(before, w.OwnSafe) {
		t.Fatalf("incomplete trail changed OwnSafe from %v to %v", before, w.OwnSafe)
	}
	if len(d.Mice) != 2 || !slices.Equal(d.Mice[0].Path, want) {
		t.Fatalf("known=%t: expected bend and safe prefix %v, got %v goals %v", known, want, d.Mice, d.Goals)
	}
}

func TestPelotonDistantScoutKeepsSafeProgress(t *testing.T) {
	w, cfg, want := pelotonBend(50, 4)
	delete(w.Visits, w.Mice[1].Position)
	w.Mice[1].Position = p{42, 10}
	w.Visits[w.Mice[1].Position] = w.TurnNo
	d := plan(t, w, cfg)
	if len(d.Mice) != 2 {
		t.Fatal(d)
	}
	path := d.Mice[0].Path
	if len(path) < 5 || len(path) > len(want) || !slices.Equal(path, want[:len(path)]) {
		t.Fatalf("expected eastward progress on %v, got %v goals %v", want, path, d.Goals)
	}
}

func TestPelotonDisabledByteIdentical(t *testing.T) {
	var pl Planner
	hash := sha256.New()
	v18Prefix(t, "18572", 25, func(w *game.World, cfg game.Config) {
		if cfg.EnablePelotonFix {
			t.Fatal("peloton unexpectedly enabled in hybrid control")
		}
		d := pl.Decide(context.Background(), w, cfg)
		clean, notes := rules.ValidateAndSanitize(w, d)
		if err := json.NewEncoder(hash).Encode([]any{clean.Command, d.Goals, notes}); err != nil {
			t.Fatal(err)
		}
	})
	if got := fmt.Sprintf("%x", hash.Sum(nil)); got != "609bb6ba98cda854442f60bce61edb82a0bdbd7888c5b1c76a9da4ad651f5194" {
		t.Fatal("V1.7.2 hybrid drift", got)
	}
}

func TestPelotonBallDistantDetour(t *testing.T) {
	mouse := m("courier", 26, 32, 4)
	mouse.Speed = 8
	w := ground(51, 65, mouse)
	w.Size = &[2]int{51, 65}
	w.Confirmed = []p{{12, 32}}
	for q := range w.Grid {
		x, y := q[0], q[1]
		if !(y == 32 && x >= 12 && x <= 44 || x == 23 && y >= 31 && y <= 33 ||
			(x == 12 || x == 44) && y >= 1 && y <= 32 || y == 1 && x >= 12 && x <= 44) {
			w.Grid[q] = game.Cell{Kind: game.Wall}
		}
	}
	w.Traps = []game.VisibleTrap{{Type: "ball", Active: true, Facing: game.Up, Position: p{23, 33}}}
	for y := 31; y <= 33; y++ {
		w.BallDangerHard[p{23, y}] = 1
	}
	var n FlatNav
	var local localSearch
	cfg := game.DefaultConfig()
	for _, on := range []bool{false, true, false} {
		cfg.EnablePelotonFix = on
		n.sync(w, cfg)
		n.wave(context.Background(), w)
		local.build(&n, mouse, localRadius, false, true)
		if local.steps(w.Confirmed[0]) >= 0 {
			t.Fatal("local search crossed a hard sweep")
		}
		west, east := n.distance(n.index(p{25, 32})), n.distance(n.index(p{27, 32}))
		if (east < west) != on || east == west {
			t.Fatalf("enabled=%v: west=%d east=%d, only the eastern detour avoids the ball", on, west, east)
		}
	}
	cfg.EnablePelotonFix = true
	d := plan(t, w, cfg)
	if len(d.Mice) != 1 || d.Mice[0].Landing(mouse.Position)[0] <= mouse.Position[0] {
		t.Fatal("planner failed to retreat toward the distant opening", d)
	}
}

func TestPelotonBallVisibilityAndCache(t *testing.T) {
	w := ground(21, 21, m("m", 1, 10, 0))
	w.Size = &[2]int{21, 21}
	q := p{8, 10}
	w.Grid[p{6, 10}], w.Grid[p{11, 10}] = game.Cell{Kind: game.Wall}, game.Cell{Kind: game.Wall}
	cfg := game.DefaultConfig()
	cfg.EnablePelotonFix = true
	var n FlatNav
	n.sync(w, cfg)
	n.wave(context.Background(), w)
	w.Traps = []game.VisibleTrap{{Type: "ball", Active: true, Facing: game.Left, Position: q}}
	n.sync(w, cfg)
	if n.cached || n.passable(n.index(q)) {
		t.Fatal("new direct sighting must invalidate wave without grid changes")
	}
	n.wave(context.Background(), w)
	w.Traps = nil
	n.sync(w, cfg)
	if !n.cached || n.passable(n.index(q)) {
		t.Fatal("lost sweep or cache when ball disappeared")
	}
	w.GridVersion++ // Rebuild without a journal.
	n.sync(w, cfg)
	for x := 7; x <= 10; x++ {
		if n.passable(n.index(p{x, 10})) {
			t.Fatal("forgot sweep on full rebuild", x)
		}
	}
	w.SetCell(p{11, 10}, game.Cell{Kind: game.Unknown})
	n.sync(w, cfg)
	if !n.passable(n.index(q)) {
		t.Fatal("obsolete sweep survived a changed wall")
	}
}

func TestPelotonBallEvidence(t *testing.T) {
	cfg := game.DefaultConfig()
	cfg.EnablePelotonFix = true
	q := p{4, 5}
	for _, tc := range []struct {
		name          string
		length        int
		facing        game.Dir
		kind          game.CellKind
		active, block bool
	}{
		{"single", 1, game.Right, game.Wall, true, true},
		{"pair", 2, game.Left, game.Floor, true, true},
		{"limit", 4, game.Right, game.Floor, true, true},
		{"long", 5, game.Right, game.Floor, true, false},
		{"unknown", 4, game.Left, game.Unknown, true, false},
		{"spawn", 3, game.Right, game.Spawn, true, false},
		{"candidate", 3, game.Left, game.ExitCandidate, true, false},
		{"exit", 3, game.Left, game.ExitConfirmed, true, false},
		{"parked", 3, game.Left, game.Floor, false, false},
		{"bad axis", 3, "bad", game.Floor, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ground(13, 11)
			w.Size = &[2]int{13, 11}
			w.Grid[p{3, 5}], w.Grid[p{4 + tc.length, 5}] = game.Cell{Kind: game.Wall}, game.Cell{Kind: game.Wall}
			w.SetCell(p{5, 5}, game.Cell{Kind: tc.kind})
			w.TrackedBalls = []game.TrackedBall{{Position: q, Facing: game.Right, Active: true}}
			w.BallDangerHard[q] = 2
			var n FlatNav
			n.sync(w, cfg)
			if !n.passable(n.index(q)) {
				t.Fatal("predictions alone blocked the global route")
			}
			w.Traps = []game.VisibleTrap{{Position: q, Facing: tc.facing, Active: tc.active, Type: "ball"}}
			before := maps.Clone(w.Grid)
			n.sync(w, cfg)
			if n.passable(n.index(q)) == tc.block || !maps.Equal(before, w.Grid) {
				t.Fatalf("blocked=%t, want %t; world must stay intact", !n.passable(n.index(q)), tc.block)
			}
		})
	}
}

func TestPelotonBallForget(t *testing.T) {
	for _, reset := range []string{"disabled", "world", "round", "geometry"} {
		t.Run(reset, func(t *testing.T) {
			w := ground(13, 11)
			w.Size = &[2]int{13, 11}
			q := p{6, 5}
			w.Grid[p{6, 3}], w.Grid[p{6, 7}] = game.Cell{Kind: game.Wall}, game.Cell{Kind: game.Wall}
			w.Traps = []game.VisibleTrap{{Position: q, Facing: game.Down, Active: true, Type: "ball"}}
			cfg := game.DefaultConfig()
			cfg.EnablePelotonFix = true
			var n FlatNav
			n.sync(w, cfg)
			w.Traps = nil
			w.SetCell(p{1, 1}, game.Cell{Kind: game.Wall})
			w.TrapsKnown[q] = game.Trap{Type: "hatch"}
			n.sync(w, cfg)
			if n.passable(n.index(q)) {
				t.Fatal("unrelated edits reopened a hidden sweep")
			}
			switch reset {
			case "disabled":
				cfg.EnablePelotonFix = false
			case "world":
				copyWorld := *w
				w = &copyWorld
			case "round":
				w.RoundID = "next"
			case "geometry":
				w.SetCell(p{6, 4}, game.Cell{Kind: game.Spawn})
			}
			n.sync(w, cfg)
			cfg.EnablePelotonFix = true
			n.sync(w, cfg)
			var fresh FlatNav
			fresh.sync(w, cfg)
			if !slices.Equal(n.cost, fresh.cost) || n.entryCost(n.index(q)) != floorCost+trapPenalty {
				t.Fatal("failed to restore current cell weights")
			}
		})
	}
}
func TestPelotonBankSweepRevision(t *testing.T) {
	w := ground(15, 11)
	w.Size = &[2]int{15, 11}
	w.Confirmed = []p{{1, 5}}
	for y := range 11 {
		if y < 4 || y > 6 {
			w.Grid[p{7, y}] = game.Cell{Kind: game.Wall}
		}
	}
	var n FlatNav
	var b bankNavigation
	cfg := game.DefaultConfig()
	cfg.EnablePelotonFix = true
	step := func(open bool) {
		t.Helper()
		n.sync(w, cfg)
		b.update(w, &n)
		if (b.distance[p{12, 5}] != 0) != open {
			t.Fatalf("open=%t, got distance %d", open, b.distance[p{12, 5}])
		}
	}
	step(true)
	w.Traps = []game.VisibleTrap{{Position: p{7, 6}, Facing: game.Up, Active: true, Type: "ball"}}
	step(false)
	w.Traps = nil
	step(false)
	cfg.EnablePelotonFix = false
	step(true)
}

func TestPelotonIsolatedRecall(t *testing.T) {
	for _, tc := range []string{
		"solo", "confirmed", "both", "ally reachable", "missing ally action", "three", "disabled", "no recall",
		"threshold", "defending", "gap", "unaccepted", "previous recall", "discovery", "late", "unknown end",
		"progress", "standing on sweep", "spawn", "no sweep",
	} {
		t.Run(tc, func(t *testing.T) {
			w := ground(31, 11, m("a", 3, 5, 1))
			w.Size = &[2]int{31, 11}
			w.RoundEndAt = w.ObservedAt.Add(145 * time.Second)
			for y := range 11 {
				if y < 4 || y > 6 || tc == "no sweep" {
					w.Grid[p{8, y}] = game.Cell{Kind: game.Wall}
				}
			}
			w.Traps = []game.VisibleTrap{{Position: p{8, 6}, Facing: game.Up, Active: true, Type: "ball"}}
			if tc == "standing on sweep" {
				w.Mice[0].Position = p{6, 5} // Entering the sweep won't itself reset radial progress.
			}
			if tc == "both" || tc == "ally reachable" || tc == "missing ally action" || tc == "three" {
				w.Mice = append(w.Mice, m("b", 4, 5, 2))
				if tc == "ally reachable" {
					w.Mice[1].Position = p{18, 5}
				} else if tc == "three" {
					w.Mice = append(w.Mice, m("c", 5, 5, 1))
				}
			}
			if tc == "confirmed" {
				w.Confirmed = []p{{28, 5}}
			}
			if tc == "discovery" {
				delete(w.Grid, p{2, 2})
			}
			cfg := game.DefaultConfig()
			cfg.EnablePelotonFix, cfg.EnableMacroNav = true, false
			if tc == "three" {
				cfg.RecallThreshold = 4
			}
			var pl Planner
			for i := 0; i <= soloWindow; i++ {
				w.TurnNo++
				if i == 17 && tc == "gap" {
					w.TurnNo++
				}
				if i == soloWindow-10 && tc == "discovery" {
					w.SetCell(p{2, 2}, game.Cell{Kind: game.Floor})
				}
				if i == soloWindow {
					switch tc {
					case "disabled":
						cfg.EnablePelotonFix = false
					case "no recall":
						cfg.EnableRecall = false
					case "threshold":
						cfg.RecallThreshold = 1
					case "defending":
						w.BallDangerHard[w.Mice[0].Position] = 1
					case "unaccepted":
						w.LastAccepted = game.Command{}
					case "missing ally action":
						w.LastAccepted.Mice = w.LastAccepted.Mice[:1]
					case "previous recall":
						w.LastAccepted.Recall = true
					case "late":
						w.RoundEndAt = w.ObservedAt.Add(144 * time.Second)
					case "unknown end":
						w.RoundEndAt = time.Time{}
					case "progress":
						w.Mice[0].Position = p{7, 5}
					case "standing on sweep":
						w.Mice[0].Position = p{8, 5}
					case "spawn":
						w.MouseSpawn = map[string]game.SpawnState{"a": game.SpawnInside}
					}
				}
				d := pl.Decide(context.Background(), w, cfg)
				want := i == soloWindow && (tc == "solo" || tc == "both" || tc == "confirmed")
				if d.Recall != want {
					t.Fatalf("i=%d recall=%t, want %t", i, d.Recall, want)
				}
				w.LastAccepted = d.Command
			}
		})
	}
}
