package strategy

import (
	"context"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

func TestLeaveSpawnAtTurnOneAndAfterZeroToFour(t *testing.T) {
	for _, turn := range []int{1, 130} {
		var tr world.Tracker
		s := game.Snapshot{RoundID: "r", Size: &[2]int{161, 161}, TurnNo: turn}
		cfg := game.DefaultConfig()
		if turn > 1 {
			prev := s
			prev.TurnNo--
			tr.Update(prev, time.Unix(int64(turn-1), 0), time.Time{}, cfg)
		}
		for y := 78; y < 82; y++ {
			s.Mice = append(s.Mice, m(string(rune('a'+y-78)), 2, y, 0))
			for x := 2; x <= 8; x++ {
				s.Cells = append(s.Cells, p{x, y})
			}
		}
		tr.Update(s, time.Unix(int64(turn), 0), time.Time{}, cfg)
		d := plan(t, &tr.World, cfg)
		for _, a := range d.Mice {
			if d.Goals[a.ID].Mode != "leave spawn" || len(a.Path) == 0 || tr.World.Grid[a.Path[len(a.Path)-1]].Kind != game.Floor {
				t.Fatal(turn, d)
			}
		}
	}
}

func TestCollisionUsesOnlyAcceptedSanitizedEndpoint(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		var tracker world.Tracker
		s := game.Snapshot{RoundID: "r", TurnNo: 127, Size: &[2]int{151, 151}, Mice: []game.Mouse{m("a", 66, 75, 2), m("b", 70, 75, 2)}}
		for x := 65; x <= 77; x++ {
			s.Cells = append(s.Cells, p{x, 75})
		}
		cfg := game.DefaultConfig()
		update := func() { tracker.Update(s, time.Unix(int64(s.TurnNo), 0), time.Time{}, cfg) }
		update()
		var pl Planner
		pl.Decide(context.Background(), &tracker.World, cfg)
		path := []p{{67, 75}, {68, 75}, {69, 75}, {70, 75}}
		raw := game.TickDecision{Command: game.Command{RoundID: s.RoundID, TurnNo: 127, Mice: []game.MouseAction{{ID: "a", Path: path}}}}
		clean, _ := rules.ValidateAndSanitize(&tracker.World, raw)
		if !slices.Equal(clean.Mice[0].Path, path[:3]) {
			t.Fatal(clean)
		}
		if accepted {
			tracker.Remember(clean.Command)
		}
		s.TurnNo++
		s.Moves = []game.MoveResult{{MouseID: "a", Reason: "collision"}}
		update()
		pl.Decide(context.Background(), &tracker.World, cfg)
		r := pl.routes["a"]
		if (r.blocked[path[2]] > s.TurnNo) != accepted || r.blocked[path[3]] != 0 || (r.CollisionStreak == 1) != accepted {
			t.Fatal(accepted, r.blocked, r.CollisionStreak)
		}
		s.TurnNo++
		update()
		pl.Decide(context.Background(), &tracker.World, cfg)
		if r.CollisionStreak != 0 {
			t.Fatal("reused stale accepted command")
		}
	}
}

// Enclose an interior pocket with a known rim before opening selected faces.
func pocket(w *game.World, x, y, width, height int) {
	for xx := x - 1; xx <= x+width; xx++ {
		for yy := y - 1; yy <= y+height; yy++ {
			if xx < x || xx == x+width || yy < y || yy == y+height {
				w.SetCell(p{xx, yy}, game.Cell{Kind: game.Wall})
			}
		}
	}
}

func TestCircularFogAndConservativePocketUpdates(t *testing.T) {
	w := ground(0, 0)
	w.Size = &[2]int{151, 151}
	var n FlatNav
	cfg := game.DefaultConfig()
	sync := func() { n.sync(w, cfg) }
	cost := func(q p, want int32) {
		t.Helper()
		if got := n.cost[n.index(q)]; got != want {
			t.Fatalf("%v: %d, want %d", q, got, want)
		}
	}
	pocket(w, 52, 70, 1, 2)
	pocket(w, 60, 70, 2, 2)
	pocket(w, 85, 70, 3, 2)
	pocket(w, 95, 70, 4, 2)
	pocket(w, 50, 85, 13, 1)
	pocket(w, 50, 80, 3, 1)
	w.SetCell(p{85, 69}, game.Cell{Kind: game.Floor})
	w.SetCell(p{86, 69}, game.Cell{Kind: game.Floor})
	w.SetCell(p{50, 79}, game.Cell{Kind: game.Floor})
	w.SetCell(p{52, 79}, game.Cell{Kind: game.Floor})
	sync()
	cost(p{0, 0}, 0)
	cost(p{150, 150}, 0)
	cost(p{0, 63}, fogCost)
	cost(p{0, 62}, 0)
	w.SetCell(p{0, 0}, game.Cell{Kind: game.Floor})
	sync()
	cost(p{0, 0}, floorCost)
	for _, q := range []p{{52, 70}, {52, 71}, {60, 70}, {60, 71}, {61, 70}, {61, 71}, {87, 71}} {
		cost(q, pinchFlag|pinchUnknownCost)
	}
	cost(p{95, 70}, pinchFlag|pinchUnknownCost)
	cost(p{98, 71}, pinchFlag|pinchUnknownCost)
	for x := 50; x < 63; x++ {
		cost(p{x, 85}, fogCost)
	}
	cost(p{51, 80}, fogCost)
	// A new observation inside the pocket opens a second, perpendicular face.
	w.SetCell(p{86, 71}, game.Cell{Kind: game.Floor})
	sync()
	cost(p{87, 70}, fogCost)
	w.SetCell(p{59, 70}, game.Cell{})
	sync()
	cost(p{61, 71}, fogCost)
	w.SetCell(p{59, 70}, game.Cell{Kind: game.Wall})
	sync()
	cost(p{61, 71}, pinchFlag|pinchUnknownCost)
	w.SetCell(p{59, 70}, game.Cell{Kind: game.Floor})
	w.SetCell(p{62, 70}, game.Cell{Kind: game.Floor})
	sync()
	cost(p{60, 71}, fogCost)
	cost(p{61, 70}, fogCost)
}

func TestDotsT239StopOnAssignedCheese(t *testing.T) {
	w := ground(0, 0, m("courier", 643, 539, 5))
	w.Size = &[2]int{823, 823}
	w.TurnNo = 238
	w.Estimate = game.Estimate{Valid: true, Center: p{411, 411}, Radius: 411}
	for x := 620; x < 650; x++ {
		for y := 532; y <= 545; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	var pl Planner
	cfg := game.DefaultConfig()
	pl.Decide(context.Background(), w, cfg)
	r := pl.routes["courier"]
	r.progressTurn = 180
	r.escapeUntil = 250
	q := p{643, 538}
	w.TurnNo = 239
	w.Loot[q] = game.Loot{Pocket: game.Pocket{Cheese: 1}, LastSeenTurn: 239}
	d := pl.Decide(context.Background(), w, cfg)
	if !slices.Equal(d.Mice[0].Path, []p{q}) || d.Goals["courier"] != (game.Goal{Mode: "loot", Target: q}) {
		t.Fatal(d)
	}
}

func TestUnsafeLootReleasesBothReservations(t *testing.T) {
	for _, danger := range []string{"ball", "dash", "hatch", "underfoot"} {
		w := ground(45, 9, m("a", 10, 4, 1))
		w.Estimate.Center = p{43, 4}
		q := p{11, 4}
		mouse := w.Mice[0]
		var n FlatNav
		cfg := game.DefaultConfig()
		n.sync(w, cfg)
		n.wave(context.Background(), w)
		r := &routeState{escapeUntil: w.TurnNo + 16}
		d := dispatch{w: w, cfg: cfg, nav: &n, bypass: new(localSearch), ends: map[p]string{mouse.Position: "a"}, targets: make(map[p]bool), routes: map[string]*routeState{"a": r}}
		j := job{mouse: mouse, route: r, search: new(localSearch)}
		j.search.build(&n, mouse, localRadius, false, false)
		switch danger {
		case "ball":
			w.BallDangerHard[q] = 1
		case "dash":
			w.DashDanger[q] = true
		case "hatch":
			w.TrapsKnown[q] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1}
		case "underfoot":
			q = mouse.Position
		}
		d.claim(&j, "loot", q)
		target, _ := d.waypoint(&j)
		if j.mode != "escape" || j.target != r.escapeGoal || target == mouse.Position || d.targets[q] || q != mouse.Position && d.ends[q] != "" {
			t.Fatal(danger, j.mode, target, j.target, d.targets, d.ends)
		}
	}
}

func TestDotsT234NewPinchInvalidatesEscapeGoal(t *testing.T) {
	w := ground(0, 0, m("a", 58, 70, 3))
	w.Size = &[2]int{151, 151}
	w.Estimate.Center = p{75, 75}
	w.TurnNo = 233
	for x := 52; x <= 62; x++ {
		for y := 65; y <= 74; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	q := p{63, 70}
	w.SetCell(p{63, 69}, game.Cell{Kind: game.Wall})
	var pl Planner
	cfg := game.DefaultConfig()
	pl.Decide(context.Background(), w, cfg)
	r := pl.routes["a"]
	r.escapeUntil = 248
	r.escapeGoal = q
	r.hasEscapeGoal = true
	r.escapeSteps = 6
	r.escapeMeasuredTurn = 233
	w.SetCell(p{63, 71}, game.Cell{Kind: game.Wall})
	w.TurnNo++
	d := pl.Decide(context.Background(), w, cfg)
	if !pl.nav.isPinch(pl.nav.index(q)) || r.hasEscapeGoal && r.escapeGoal == q || d.Goals["a"].Target == q {
		t.Fatal(d.Goals, r.escapeGoal)
	}
}

func TestDeepUEscapeHoldsPathBeyondFourTurns(t *testing.T) {
	w := ground(0, 0, m("courier", 60, 70, 4))
	w.Size = &[2]int{161, 161}
	w.Estimate.Center = p{80, 80}
	w.TurnNo = 200
	for x := 56; x <= 83; x++ {
		for y := 46; y <= 84; y++ {
			kind := game.Wall
			if x == 60 && y >= 50 && y <= 70 || y == 50 && x >= 60 && x <= 64 || x == 64 && y >= 50 && y <= 80 || y == 80 && x >= 64 && x <= 80 {
				kind = game.Floor
			}
			w.SetCell(p{x, y}, game.Cell{Kind: kind})
		}
	}
	side := p{59, 63}
	w.SetCell(side, game.Cell{})
	w.Confirmed = []p{{80, 80}}
	var pl Planner
	cfg := game.DefaultConfig()
	pl.Decide(context.Background(), w, cfg)
	r := pl.routes["courier"]
	r.StallStreak = 9
	var goal p
	for step := 1; step <= 10; step++ {
		w.TurnNo++
		if step == 3 {
			w.SetCell(side, game.Cell{Kind: game.Floor})
		}
		d := pl.Decide(context.Background(), w, cfg)
		if step == 1 {
			goal = r.escapeGoal
		}
		if step <= 5 && (!r.hasEscapeGoal || r.escapeGoal != goal || d.Goals["courier"].Mode != "escape") {
			t.Fatal("lost U branch", step, goal, r.escapeGoal, d.Goals)
		}
		path := d.Mice[0].Path
		if len(path) == 0 {
			t.Fatal(step, d)
		}
		w.Mice[0].Position = path[len(path)-1]
		if step == 5 && w.Mice[0].Position != goal {
			t.Fatal("failed to traverse 25-step bend", goal, w.Mice[0].Position)
		}
		if step > 5 && w.Mice[0].Position[0] == 64 && w.Mice[0].Position[1] >= 68 {
			return
		}
	}
	t.Fatal("did not exit the deep U", w.Mice[0].Position)
}

func TestDotsT287To306ClosedFiftyStepCircuit(t *testing.T) {
	w := ground(0, 0, m("a", 50, 50, 3))
	w.Size = &[2]int{151, 151}
	w.Estimate.Center = p{75, 75}
	for x := 40; x <= 68; x++ {
		for y := 46; y <= 64; y++ {
			kind := game.Wall
			if (x == 50 || x == 65) && y >= 50 && y <= 60 || (y == 50 || y == 60) && x >= 50 && x <= 65 || y == 50 && x <= 50 {
				kind = game.Floor
			}
			w.SetCell(p{x, y}, game.Cell{Kind: kind})
		}
	}
	ends := []p{{50, 50}, {55, 50}, {60, 50}, {65, 50}, {65, 55}, {65, 60}, {60, 60}, {55, 60}, {50, 60}, {50, 55}}
	var pl Planner
	cfg := game.DefaultConfig()
	for i, q := range ends {
		w.TurnNo = 287 + i
		w.Mice[0].Position = q
		w.Visits[q] = w.TurnNo
		pl.Decide(context.Background(), w, cfg)
	}
	w.Mice[0].Position = ends[0]
	departed := false
	for w.TurnNo = 297; w.TurnNo <= 306; w.TurnNo++ {
		d := pl.Decide(context.Background(), w, cfg)
		r := pl.routes["a"]
		if w.TurnNo == 297 && (len(r.loopSectors) == 0 || d.Goals["a"].Mode != "escape") {
			t.Fatal("missed cycle", r.loopSectors, d.Goals)
		}
		if path := d.Mice[0].Path; len(path) > 0 {
			w.Mice[0].Position = path[len(path)-1]
		}
		if w.Mice[0].Position[0] < 50 {
			departed = true
		}
		if departed && slices.Contains(ends, w.Mice[0].Position) {
			t.Fatal("reentered circuit", w.TurnNo, w.Mice[0].Position)
		}
		w.Visits[w.Mice[0].Position] = w.TurnNo
	}
	if !departed {
		t.Fatal("did not take unexplored branch")
	}
	r := pl.routes["a"]
	q := p{52, 52}
	w.SetCell(q, game.Cell{})
	pl.nav.sync(w, cfg)
	w.SetCell(q, game.Cell{Kind: game.Floor})
	pl.Decide(context.Background(), w, cfg)
	if _, ok := r.loopSectors[sector(q)]; ok {
		t.Fatal("fresh discovery retained sector penalty")
	}
}

func TestEscapeHasFiniteHorizon(t *testing.T) {
	w := ground(0, 0, m("a", 52, 75, 3))
	w.Size = &[2]int{151, 151}
	w.Estimate.Center = p{75, 75}
	for x := 50; x < 82; x++ {
		for y := 72; y <= 78; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	w.TurnNo = 100
	w.Mice[0].Speed = 1
	var pl Planner
	cfg := game.DefaultConfig()
	pl.Decide(context.Background(), w, cfg)
	r := pl.routes["a"]
	r.escapeUntil = 117
	r.escapeGoal = p{76, 75}
	r.hasEscapeGoal = true
	r.escapeSteps = 25
	r.escapeMeasuredTurn = 100
	for turn := 101; turn <= 117; turn++ {
		w.TurnNo = turn
		d := pl.Decide(context.Background(), w, cfg)
		if (d.Goals["a"].Mode == "escape") != (turn < 117) {
			t.Fatal(turn, d.Goals, r.escapeUntil)
		}
		path := d.Mice[0].Path
		if len(path) > 0 {
			w.Mice[0].Position = path[len(path)-1]
		}
	}
}

func benchmarkPockets() (*game.World, []p) {
	w := ground(0, 0)
	w.Size = &[2]int{911, 911}
	doors := make([]p, 0, 500)
	for i := 0; i < 500; i++ {
		x, y := 330+i%25*8, 335+i/25*9
		pocket(w, x, y, 2, 2)
		doors = append(doors, p{x - 1, y})
	}
	return w, doors
}

func BenchmarkFlatNavColdSync911(b *testing.B) {
	w, _ := benchmarkPockets()
	cfg := game.DefaultConfig()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		var n FlatNav
		n.sync(w, cfg)
		if n.cost[n.index(p{330, 335})] != pinchFlag|pinchUnknownCost {
			b.Fatal("missing pocket")
		}
	}
}

func BenchmarkFlatNav500Dirty911(b *testing.B) {
	w, doors := benchmarkPockets()
	cfg := game.DefaultConfig()
	var n FlatNav
	n.sync(w, cfg)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		kind := game.Unknown
		if i%2 == 1 {
			kind = game.Wall
		}
		for _, q := range doors {
			w.SetCell(q, game.Cell{Kind: kind})
		}
		n.sync(w, cfg)
		want := int32(fogCost)
		if kind == game.Wall {
			want = pinchFlag | pinchUnknownCost
		}
		if n.cost[n.index(p{330, 335})] != want {
			b.Fatal(i, want)
		}
	}
}
