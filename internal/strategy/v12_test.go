package strategy

import (
	"context"
	"testing"
	"time"

	"datsescape/internal/game"
)

func TestCourierAvoidsLandingInsideReturningSweep(t *testing.T) {
	mouse := m("courier", 0, 0, 4)
	mouse.Speed = 5
	w := ground(16, 1, mouse)
	w.Size = &[2]int{16, 1}
	w.Confirmed = []p{{15, 0}}
	w.NextBallSweep = map[p]bool{{4, 0}: true, {5, 0}: true, {6, 0}: true}
	for cap, want := range []p{{4, 0}, {5, 0}} {
		w.Mice[0].Equipment.Cap = cap
		path := plan(t, w, game.DefaultConfig()).Mice[0].Path
		if len(path) == 0 || path[len(path)-1] != want {
			t.Fatal(cap, path)
		}
	}
	d := dispatch{w: w}
	w.TrapsKnown[p{3, 0}] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1}
	if !d.trappedByNextSweep(mouse, p{4, 0}, false) {
		t.Fatal("only side opening is a reactivating hatch")
	}
}

func TestScoutSeesBlindBendFromKnownCorner(t *testing.T) {
	mouse := m("scout", 2, 2, 0)
	w := ground(0, 0, mouse)
	prefix := []p{{3, 2}, {4, 2}, {4, 3}}
	for _, q := range prefix[:2] {
		w.SetCell(q, game.Cell{Kind: game.Floor})
	}
	d := dispatch{w: w, ends: make(map[p]string)}
	j := job{mouse: mouse}
	path := d.finishPrefix(&j, prefix)
	if len(path) != 2 || path[1] != prefix[1] {
		t.Fatal("blind turn", path)
	}
	d.ends[prefix[1]] = "ally"
	if path = d.finishPrefix(&j, prefix); len(path) != 3 {
		t.Fatal("stopped on a reserved landing", path)
	}
	delete(d.ends, prefix[1])
	w.SetCell(p{5, 3}, game.Cell{Kind: game.Floor})
	if path = d.finishPrefix(&j, prefix); len(path) != 3 {
		t.Fatal("failed to probe a visible continuation", path)
	}
}

func TestPinchWallChangesAndGeometricExclusions(t *testing.T) {
	w := ground(0, 0)
	w.Size = &[2]int{151, 151}
	var n FlatNav
	cfg := game.DefaultConfig()
	wall := func(q p, k game.CellKind) { w.SetCell(q, game.Cell{Kind: k}) }
	cost := func(q p) int32 { return n.entryCost(n.index(q)) }
	in := p{90, 80}
	for _, q := range []p{in, {78, 75}, {77, 74}, {125, 75}, {112, 110}, {143, 75}} {
		wall(q.Add(p{0, -1}), game.Wall)
		wall(q.Add(p{0, 1}), game.Wall)
	}
	n.sync(w, cfg)
	if cost(in) != 650 {
		t.Fatal("full rebuild", cost(in))
	}
	for _, q := range []p{{78, 75}, {77, 74}, {125, 75}, {112, 110}, {143, 75}} {
		if cost(q) != fogCost {
			t.Fatal("exit, border or Euclidean radius", q, cost(q))
		}
	}
	q := p{88, 77}
	left, right := q.Add(p{-1, 0}), q.Add(p{1, 0})
	wall(left, game.Wall)
	n.sync(w, cfg)
	if cost(q) != fogCost {
		t.Fatal(cost(q))
	}
	wall(right, game.Wall)
	n.sync(w, cfg)
	if cost(q) != pinchUnknownCost || !n.isPinch(n.index(q)) || n.mouseStep(w.StepsFor(game.Mouse{}), q.Add(p{0, -1}), q, n.index(q), false) {
		t.Fatal("strict pinch", cost(q))
	}
	wall(left, game.Floor)
	n.sync(w, cfg)
	if cost(q) != fogCost {
		t.Fatal("removed wall", cost(q))
	}
}

func TestT324To325WoundedCourier(t *testing.T) {
	m := m("8fe35914", 435, 299, 7)
	m.HP, m.Speed, m.Equipment.Belt = 50, 7, 1
	w := ground(0, 0, m)
	w.TurnNo = 324
	w.Size = &[2]int{823, 823}
	w.Estimate = game.Estimate{Valid: true, Center: p{411, 411}, Radius: 411}
	for x := 420; x <= 449; x++ {
		for y := 285; y <= 315; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	old := p{435, 302}
	cheese := p{440, 300}
	w.Loot[cheese] = game.Loot{Pocket: game.Pocket{Cheese: 1}, LastSeenTurn: 324}
	w.OwnSafe = map[p]bool{m.Position: true}
	for x := 435; x <= 440; x++ {
		w.OwnSafe[p{x, 300}] = true
	}
	got := plan(t, w, game.DefaultConfig())
	if got.Goals[m.ID].Target != cheese || len(got.Mice[0].Path) == 0 {
		t.Fatal(got)
	}
	for _, q := range got.Mice[0].Path {
		if q == old {
			t.Fatal("walked into original hatch", got)
		}
	}
	d := dispatch{w: w, cfg: game.DefaultConfig()}
	if d.lootValue(m, cheese, 16) <= 0 || d.lootValue(m, cheese, 16.1) > 0 {
		t.Fatal("cheese detour boundary")
	}
	for _, l := range []game.Loot{{Equipment: game.Equipment{Cap: 1}}, {Bag: true}} {
		l.LastSeenTurn = 324
		w.Loot[cheese] = l
		if d.lootValue(m, cheese, 12) <= 0 || d.lootValue(m, cheese, 12.1) > 0 {
			t.Fatal("cap/bag boundary", l)
		}
	}
	m.Pocket.Coins = 3
	w.Loot[old] = game.Loot{Pocket: game.Pocket{Coins: 1}, LastSeenTurn: 324}
	if d.lootValue(m, old, 2) != 0 {
		t.Fatal("full wounded courier diverted for loose coins")
	}
}

func TestTrailEntryIncludesLandingAndKeepsWave(t *testing.T) {
	w := ground(60, 60, m("cargo", 4, 2, 2))
	cfg := game.DefaultConfig()
	w.Size = &[2]int{60, 60}
	w.Mice[0].Speed = 1
	w.Estimate.Center = p{50, 45}
	c := p{5, 2}
	other := p{4, 3}
	w.OwnSafe = map[p]bool{other: true}
	w.EnemySafe = map[p]bool{c: true}
	d := dispatch{w: w, cfg: cfg}
	if d.trailPenalty(w.Mice[0]) != 14 || trailEntry(w, c, game.Floor, 14) != 7 || trailEntry(w, other, game.Floor, 14) != 0 || trailEntry(w, p{5, 3}, game.Floor, 14) != 14 {
		t.Fatal("trail price")
	}
	var planner Planner
	first := planner.Decide(context.Background(), w, cfg)
	if end := first.Mice[0].Path; len(end) != 1 || end[0] != other {
		t.Fatal("ignored safe final step", first)
	}
	gen, version := planner.nav.gen, w.GridVersion
	delete(w.OwnSafe, other)
	w.OwnSafe[c] = true
	w.TurnNo++
	next := planner.Decide(context.Background(), w, cfg)
	if a := next.Mice[0]; len(a.Path) != 1 || a.Path[0] != c || gen != planner.nav.gen || version != w.GridVersion {
		t.Fatal("trail changes must remain local", next)
	}
}

func TestScoutsReleaseAnchorsAndEscapeStall(t *testing.T) {
	w := ground(0, 0, m("a", 10, 15, 0), m("b", 10, 16, 1))
	w.Size = &[2]int{121, 121}
	w.Estimate.Center = p{60, 60}
	for x := 8; x < 33; x++ {
		for y := 5; y <= 30; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	var pl Planner
	cfg := game.DefaultConfig()
	cfg.EnableMacroNav = false // Exercise local branch anchors in the FlatNav fallback.
	pl.Decide(context.Background(), w, cfg)
	a, b := pl.routes["a"], pl.routes["b"]
	if !a.anchored || !b.anchored || a.branchAnchor.Dist(b.branchAnchor) < 10 || pl.nav.gen != 1 {
		t.Fatal(a, b, pl.nav.gen)
	}
	w.TurnNo++
	w.Mice[0].Pocket.Coins = 2
	w.Mice[1].HP = 50
	pl.Decide(context.Background(), w, cfg)
	if a.anchored || b.anchored || scout(w.Mice[0]) || scout(w.Mice[1]) {
		t.Fatal("protected mice kept anchors")
	}
	w.Moves = []game.MoveResult{{MouseID: "a", Reason: "collision"}}
	for range 2 {
		w.LastAccepted = game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{{ID: "a", Path: []p{{11, 15}}}}}
		w.TurnNo++
		pl.Decide(context.Background(), w, cfg)
	}
	if a.escapeUntil != w.TurnNo+maxEscapeTurns {
		t.Fatal("two collisions", a)
	}
	for range 7 {
		w.TurnNo++
		pl.Decide(context.Background(), w, cfg)
	}
	if b.escapeUntil != w.TurnNo+maxEscapeTurns {
		t.Fatal("ten turns without progress", b)
	}
	w.Expedition.Number++
	pl.Decide(context.Background(), w, cfg)
	if pl.routes["a"] == a || pl.routes["b"].escapeUntil != 0 {
		t.Fatal("respawn retained routes")
	}
}

func TestRecallFourInConfigCannotRecallThree(t *testing.T) {
	w := ground(81, 3, m("a", 0, 0, 0), m("b", 0, 1, 0), m("c", 0, 2, 0))
	w.Confirmed = []p{{80, 1}}
	w.Expedition = game.Expedition{Completed: 1, Rate: 10, AverageTurns: 12}
	w.RoundEndAt = w.ObservedAt.Add(time.Hour)
	cfg := game.DefaultConfig()
	cfg.RecallThreshold = 4
	if d := plan(t, w, cfg); d.Recall || len(d.Mice) != 3 {
		t.Fatal(d)
	}
	w.Mice = w.Mice[:2]
	if d := plan(t, w, cfg); !d.Recall {
		t.Fatal(d)
	}
}

func TestDefendDoubleSweepConsumesOneCap(t *testing.T) {
	m := m("m", 0, 0, 2)
	m.Equipment.Cap = 1
	m.HP = 50
	m.Pocket.Cheese = 1
	if a, _ := defend(m, [4]int{}, 2, false); a.Heal != 1 {
		t.Fatal("must survive 75 damage after the cap", a)
	}
	if game.BallDamage(2, 0) != 150 || game.BallDamage(2, 1) != 75 {
		t.Fatal("ball damage")
	}
}
