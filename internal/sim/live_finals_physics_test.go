package sim

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"datsescape/internal/game"
)

// A small controlled patch of floor, not a reconstruction of unseen geometry.
func finalsPatch(teams, size int, origin point) *Engine {
	a := newArena(size)
	a.live, a.hard, a.finals = true, true, true
	for y := -20; y <= 20; y++ {
		for x := -20; x <= 20; x++ {
			a.carve(origin.Add(point{x, y}))
		}
	}
	rules := DefaultRules()
	rules.BallDisarmTurns = 0
	return newEngine(a, 42, 900, teamNames(teams, 1), 1, rules)
}

func TestFinalsFOVNoCornerPeekAndSameRivalView(t *testing.T) {
	e := finalsPatch(2, 61, point{27, 27})
	u := mouse(e, 0, point{12, 12}, game.Right)
	wall, hidden := point{12, 11}, point{13, 9}
	e.board.floor[e.board.index(wall)] = false
	legacy := hardField(1)
	legacy.board.floor[legacy.board.index(wall)] = false
	if !slices.Contains(legacy.vision(u.Mouse), hidden) {
		t.Fatal("live-hard must retain the extra cast from the tile ahead")
	}
	v := mouse(e, squad, point{35, 12}, game.Left)
	s := e.Snapshot(0)
	if !slices.Contains(s.Walls, wall) || slices.Contains(s.Cells, hidden) ||
		!slices.Contains(s.Cells, point{12, 16}) || slices.Contains(s.Cells, point{11, 12}) {
		t.Fatal("expected a single forward half-plane from the actual position")
	}
	if seen := e.Snapshot(1).Enemy; len(seen) != 1 || seen[0].ID != u.ID ||
		!slices.Equal(seen[0].SeenBy, []string{v.ID}) || u.Position.Dist(v.Position) <= rivalSight {
		t.Fatalf("rival should have full sight beyond the legacy local radius: %+v", seen)
	}
	blocker := mouse(e, 1, point{18, 12}, game.Left)
	if s := e.Snapshot(1); len(s.Enemy) != 1 || s.Enemy[0].ID != blocker.ID {
		t.Fatalf("cached static view leaked a mouse behind another: %+v", s.Enemy)
	}
}

func TestFinalsStaticTrapCooldown(t *testing.T) {
	for _, tc := range []struct {
		kind, reason string
		n            int
		p            point
	}{
		{"hatch", "trap", 466, point{240, 439}},
		{"teleport", "teleport", 25, point{163, 659}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			// 18532 observed intervals. Reposition between trials, not during
			// a command, to test a real crossing at N+4 and again at N+5.
			e := finalsPatch(1, 823, tc.p)
			e.turn = tc.n
			start, end := tc.p.Add(point{-1, 0}), tc.p.Add(point{1, 0})
			u := mouse(e, 0, start, game.Right)
			e.board.traps[tc.p] = game.Trap{Type: tc.kind}
			step(e, move(u, tc.p, end))
			if m := e.teams[0].moves[0]; m.Reason != tc.reason || m.Steps != 1 || e.board.traps[tc.p].ActiveAgainTurn != tc.n+5 {
				t.Fatalf("first trigger: %+v / %+v", m, e.board.traps)
			}
			delete(e.occ, u.Position)
			u.Position, e.occ[start] = start, 0
			for e.turn < tc.n+4 {
				step(e)
			}
			step(e, move(u, tc.p, end))
			if m := e.teams[0].moves[0]; u.Position != end || !m.Completed || m.Steps != 2 {
				t.Fatalf("N+4 should pass: %+v", m)
			}
			step(e, move(u, tc.p, start))
			if m := e.teams[0].moves[0]; m.Reason != tc.reason || m.Steps != 1 || e.board.traps[tc.p].ActiveAgainTurn != tc.n+10 {
				t.Fatalf("N+5 should trigger: %+v / %+v", m, e.board.traps)
			}
			legacy := hardField(1)
			p := point{10, 10}
			mouse(legacy, 0, p, game.Right)
			legacy.board.traps[p] = game.Trap{Type: tc.kind}
			step(legacy)
			if legacy.board.traps[p].ActiveAgainTurn != 7 {
				t.Fatal("live-hard must still trigger at N+6")
			}
		})
	}
}

func TestFinalsBagContentsFollowStandingTeamNotOwner(t *testing.T) {
	const raw = `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":2,"rawResp":{"roundId":"r","turnNo":2,"bags":[{"position":[21,20],"coins":3,"cheese":2,"boots":1,"belt":1,"armor":1,"cap":1},{"position":[21,21]}]}}`
	o, err := ReadAnchorOverlay(strings.NewReader(raw), "r", 2)
	if err != nil {
		t.Fatal(err)
	}
	e := finalsPatch(2, 61, point{30, 30})
	o.applyItems(e.board, stream(42, 4))
	p := point{21, 20}
	e.board.bags[p][0].owner = 0 // a friendly drop for team 0
	a := mouse(e, 0, point{20, 20}, game.Right)
	b := mouse(e, squad, point{22, 20}, game.Left)
	masked := game.LootBag{Position: p}
	full := game.LootBag{Position: p, Coins: 3, Cheese: 2, Boots: 1, Belt: 1, Armor: 1, Cap: 1}
	check := func(team int, want game.LootBag) {
		t.Helper()
		got := e.Snapshot(team).Bags
		if !slices.Contains(got, want) {
			t.Fatalf("team %d sees %+v; wanted %+v", team, got, want)
		}
	}
	check(0, masked)
	check(1, masked)
	b.Pocket, b.Equipment = game.Pocket{Coins: 7, Cheese: 4}, game.Equipment{Boots: 1, Belt: 1, Armor: 1, Cap: 1}
	step(e, move(b, p))
	check(0, masked)
	check(1, full) // full pockets leave all six fields on the foreign bag
	step(e, move(b, point{22, 20}))
	step(e, game.MouseAction{ID: b.ID, Facing: game.Left})
	check(1, masked)
	step(e, move(a, p))
	if a.Pocket.Coins != 3 || a.Pocket.Cheese != 2 || a.Equipment != b.Equipment || len(e.board.bags[p]) != 0 {
		t.Fatalf("masking changed pickup or lost anchor cap: %+v", a)
	}
	if bags := e.board.bags[point{21, 21}]; len(bags) != 1 || bags[0].Inventory != (game.Inventory{}) {
		t.Fatalf("masked anchor bag gained synthetic resources: %v", bags)
	}
}

func TestFinalsExitImmunity(t *testing.T) {
	e := finalsPatch(1, 61, point{30, 30})
	u := mouse(e, 0, point{15, 15}, game.Right)
	e.board.group[e.board.index(u.Position)] = 1
	step(e, move(u, point{16, 15}))
	if u.ImmunityTurns != 4 {
		t.Fatalf("expected 4 on first arena after leaving: %+v", u)
	}
	step(e)
	if u.ImmunityTurns != 3 {
		t.Fatal("immunity did not decrement on the next turn")
	}
}

func TestFinalsImpactAndBagControls(t *testing.T) {
	// Controlled ball lanes: only the route, impact and outcome are at
	// issue; the full unseen trajectory isn't known from the recordings.
	for _, hp := range []int{100, 75} {
		start, impact, end := point{712, 276}, point{712, 272}, point{711, 272}
		e := finalsPatch(1, 823, start)
		e.turn = 806
		u := mouse(e, 0, start, game.Up)
		u.HP = hp
		e.board.balls = []ball{{pos: point{709, 272}, facing: game.Right}}
		e.board.bags[end] = []bag{{owner: -1, Inventory: game.Inventory{Pocket: game.Pocket{Coins: 3}}}}
		if hp == 75 {
			u.Pocket.Coins = 2 // lethal counterfactual, not the recorded case
		}
		step(e, move(u, point{712, 275}, point{712, 274}, point{712, 273}, impact, end))
		m := e.teams[0].moves[0]
		if hp == 100 {
			if !u.live || u.Position != end || !m.Completed || m.Steps != 5 || u.HP != 25 || u.Pocket.Coins != 3 {
				t.Fatalf("18532 T806: nonlethal hit must not truncate pickup: %+v %+v", u, m)
			}
		} else if u.live || u.Position != impact || m.Steps != 4 || m.Reason != "trap" ||
			len(e.board.bags[impact]) != 1 || e.board.bags[impact][0].Coins != 2 || e.teams[0].Finals.GrossCoinsDroppedBall != 2 {
			t.Fatalf("lethal hit must drop cargo at impact: %+v %+v", u, m)
		}
	}
	// 18532 T809: a visible masked bag and 5/5 steps did not imply a
	// completed pickup. The logged cause was a hatch on the same tile.
	start, end := point{707, 276}, point{707, 281}
	e := finalsPatch(1, 823, start)
	e.turn = 809
	u := mouse(e, 0, start, game.Down)
	u.HP, u.Pocket.Coins = 25, 3
	e.board.bags[end] = []bag{{owner: -1}}
	e.board.traps[end] = game.Trap{Type: "hatch"}
	if !slices.Contains(e.Snapshot(0).Bags, game.LootBag{Position: end}) {
		t.Fatal("masked bag must be visible before the move")
	}
	step(e, move(u, point{707, 277}, point{707, 278}, point{707, 279}, point{707, 280}, end))
	m := e.teams[0].moves[0]
	if u.live || m.Completed || m.Steps != 5 || m.Requested != 5 || m.Reason != "trap" ||
		e.teams[0].Losses.Hatch != 1 || e.teams[0].Finals.GrossCoinsDroppedHatch != 3 ||
		len(e.board.bags[end]) != 2 || e.board.bags[end][1].Coins != 3 {
		t.Fatalf("18532 T809: hatch death before pickup: %+v %+v", u, m)
	}
}

func TestFinalsCompositeDeathHasOneFinalCause(t *testing.T) {
	start, end := point{384, 365}, point{384, 370}
	e := finalsPatch(1, 823, start)
	e.turn = 643
	u := mouse(e, 0, start, game.Down)
	u.Equipment.Boots, u.Equipment.Belt, u.Speed, u.Pocket.Coins = 1, 1, 7, 7
	e.board.balls = []ball{{pos: point{381, 367}, facing: game.Right}}
	e.board.traps[end] = game.Trap{Type: "hatch"}
	step(e, move(u, point{384, 366}, point{384, 367}, point{384, 368}, point{384, 369}, end, point{384, 371}, point{384, 372}))
	s, m := e.teams[0], e.teams[0].moves[0]
	if u.live || u.Position != end || m.Requested != 7 || m.Steps != 5 || s.Losses.Ball != 0 || s.Losses.Hatch != 1 ||
		s.Finals.GrossCoinsDroppedBall != 0 || s.Finals.GrossCoinsDroppedHatch != 7 || !hasHardLog(e, "rolling ball, damage 75") {
		t.Fatalf("18531 T643: hit then hatch, no double attribution: %+v %+v", m, s.Finals)
	}
}

func TestFinalsMetricsByDeathTileAndRecovery(t *testing.T) {
	e := finalsPatch(2, 823, point{411, 411})
	for i, d := range []int{35, 36, 310, 311} {
		u := mouse(e, i, e.board.center.Add(point{d, 0}), game.Right)
		u.Pocket.Coins = i
		e.remove(i, "enemy")
	}
	// Recover the edge bag and lose those three coins twice more.
	for _, cause := range []string{"ball", "hatch"} {
		u := mouse(e, 4, e.board.center.Add(point{311, 0}), game.Right)
		e.pickup(u)
		e.remove(4, cause)
	}
	want := FinalsMetrics{EnemyDeathsEdge: 1, EnemyDeathsMiddle: 2, EnemyDeathsCenter: 1, GrossCoinsDroppedEnemy: 6, GrossCoinsDroppedBall: 3, GrossCoinsDroppedHatch: 3}
	s := e.teams[0].Stats
	if *s.Finals != want || s.Losses.Enemy != 4 || s.PickedCoins != 6 || e.teams[1].Finals == s.Finals {
		t.Fatalf("zone boundaries or gross attribution: %+v, stats=%+v", s.Finals, s)
	}
	var combined FinalsMetrics
	combined.Add(*s.Finals)
	combined.Add(*s.Finals)
	if combined != (FinalsMetrics{EnemyDeathsEdge: 2, EnemyDeathsMiddle: 4, EnemyDeathsCenter: 2, GrossCoinsDroppedEnemy: 12, GrossCoinsDroppedBall: 6, GrossCoinsDroppedHatch: 6}) {
		t.Fatalf("aggregation lost counters: %+v", combined)
	}
	legacy := hardField(1)
	mouse(legacy, 0, point{10, 10}, game.Left).Pocket.Coins = 3
	legacy.remove(0, "enemy")
	if b, err := json.Marshal(legacy.teams[0].Stats); err != nil || strings.Contains(string(b), "Finals") {
		t.Fatalf("legacy JSON changed: %s / %v", b, err)
	}
}

func TestFinalsGeneratedHatchMarginOnly(t *testing.T) {
	generate := func(r Densities, o *Overlay) *arena {
		t.Helper()
		a, err := generateProfile(201, 8, 42, r, o, "live-finals")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := generate(Densities{Hatch: 1}, nil)
	b := generate(Densities{Teleport: 1, Ball: 1}, nil)
	var near, exact int
	var witness point
	for _, p := range a.supply[2] {
		d2 := a.size * a.size
		for _, r := range a.rooms {
			for _, q := range r.spawnCells() {
				d2 = min(d2, sq(p.Sub(q)))
			}
		}
		if (a.traps[p].Type == "hatch") != (d2 >= 15*15) {
			t.Fatalf("hatch eligibility at %v, squared distance %d", p, d2)
		}
		if b.traps[p].Type != "teleport" {
			t.Fatalf("teleport was accidentally excluded too at %v", p)
		}
		if d2 < 15*15 {
			near++
			if d2 == 10*10 {
				witness = p
			}
		}
		if d2 == 15*15 {
			exact++
		}
	}
	if near == 0 || exact == 0 || len(b.balls) != len(a.supply[2]) || witness == (point{}) {
		t.Fatalf("margin controls: near=%d, exact=%d, balls=%d, witness=%v", near, exact, len(b.balls), witness)
	}
	o := &Overlay{traps: make(map[point]string)}
	o.trap(witness, "hatch")
	if c := generate(Densities{}, o); c.traps[witness].Type != "hatch" || len(c.traps) != 1 {
		t.Fatal("a known overlay hatch is evidence, not a generated sample")
	}
}

func checkFinalsFrequency(t *testing.T, n, observed int, probability float64) {
	t.Helper()
	expected := float64(n) * probability
	if n == 0 || math.Abs(float64(observed)-expected) > 5*math.Sqrt(expected*(1-probability)) {
		t.Fatalf("%d/%d observations inconsistent with %.6f", observed, n, probability)
	}
}

func TestFinalsPeripheralLootAndReplenishment(t *testing.T) {
	a, err := generateProfile(823, 70, 42, ProfileDefaults("live-hard").Densities, nil, "live-finals")
	if err != nil || !a.finals || !a.live || !a.hard {
		t.Fatalf("expected finals profile with hard mechanics: %v", err)
	}
	for band, rates := range [][2]float64{{.005, .0065}, {.00072, .0015}} {
		var coins, cheese int
		for _, p := range a.supply[band] {
			if (16*sq(p.Sub(a.center)) > 9*a.radius*a.radius) != (band == 1) || a.spawn(p) != 0 || a.exit(p) {
				t.Fatalf("wrong supply band %d at %v", band, p)
			}
			coins += a.loose[p].Coins
			cheese += a.loose[p].Cheese
		}
		n := len(a.supply[band])
		t.Logf("seed=42 band=%d eligible=%d coin=%d cheese=%d", band, n, coins, cheese)
		checkFinalsFrequency(t, n, coins, rates[0])
		checkFinalsFrequency(t, n, cheese, rates[1])
	}
	// Equal-size one-cell pools make the expected replacement odds explicit.
	e := finalsPatch(1, 61, point{30, 30})
	in, out := point{20, 20}, point{10, 10}
	e.board.supply = [3][]point{{in}, {out}, {in, out}}
	var coin, cheese int
	const trials = 10000
	for range trials {
		clear(e.board.loose)
		e.pending = [3]int{1, 1, 0}
		e.restock()
		coin += e.board.loose[out].Coins
		cheese += e.board.loose[out].Cheese
	}
	checkFinalsFrequency(t, trials, coin, .00072/(.005+.00072))
	checkFinalsFrequency(t, trials, cheese, .0015/(.0065+.0015))
}
