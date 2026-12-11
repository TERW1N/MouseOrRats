package strategy

import (
	"context"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func TestAlliesCrossSingleMouthInOneTurn(t *testing.T) {
	w := ground(6, 1, m("a", 0, 0, 5), m("b", 1, 0, 5))
	w.Size = &[2]int{6, 1}
	w.Confirmed = []p{{3, 0}, {4, 0}}
	for _, q := range w.Confirmed {
		w.Grid[q] = game.Cell{Kind: game.ExitConfirmed}
	}
	d := plan(t, w, game.DefaultConfig())
	ends := map[p]bool{}
	for _, a := range d.Mice {
		if !slices.Contains(a.Path, p{2, 0}) {
			t.Fatal("both routes must cross the mouth", d)
		}
		end := a.Path[len(a.Path)-1]
		if !slices.Contains(w.Confirmed, end) || ends[end] {
			t.Fatal("conflicting landings", d)
		}
		ends[end] = true
	}
	if len(ends) != 2 {
		t.Fatal(d)
	}
}

func TestKnownPrefixAndFrontierProbe(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		start, coins, hp, knownEnd int
		facing                     game.Dir
		want                       int
		turn                       game.Dir
	}{
		{"courier advances on known floor", 1, 2, 100, 4, game.Right, 4, ""},
		{"injured scout uses known floor", 1, 1, 75, 4, game.Right, 4, ""},
		{"frontier turn", 4, 2, 100, 4, game.Left, 4, game.Right},
		{"frontier probe after turn", 4, 2, 100, 4, game.Right, 5, ""},
		{"scout ends on first unknown", 1, 1, 100, 4, game.Right, 5, ""},
		{"blind spawn scout", 0, 0, 100, 0, game.Left, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ground(0, 0, m("m", tc.start, 20, tc.coins))
			w.Size = &[2]int{41, 41}
			w.Estimate.Center = p{30, 20}
			for x := 0; x < 41; x++ {
				w.Grid[p{x, 19}] = game.Cell{Kind: game.Wall}
				w.Grid[p{x, 21}] = game.Cell{Kind: game.Wall}
				if x <= tc.knownEnd {
					w.Grid[p{x, 20}] = game.Cell{Kind: game.Floor}
				}
			}
			w.Mice[0].HP, w.Mice[0].Facing = tc.hp, tc.facing
			if tc.name == "blind spawn scout" {
				w.Grid[w.Mice[0].Position] = game.Cell{Kind: game.Spawn, SpawnGroup: 1}
			}
			d := plan(t, w, game.DefaultConfig())
			a := d.Mice[0]
			end := w.Mice[0].Position
			fog := 0
			for i, q := range a.Path {
				if q.Dist(end) != 1 {
					t.Fatal(a)
				}
				if w.Grid[q].Kind == game.Unknown {
					fog++
					if i != len(a.Path)-1 {
						t.Fatal("blind transit", a)
					}
				}
				end = q
			}
			if fog > 1 || end != (p{tc.want, 20}) || a.Facing != tc.turn {
				t.Fatal(a)
			}
		})
	}
}
func TestLastDirChosenAmongPredecessors(t *testing.T) {
	w := ground(45, 7, m("m", 2, 2, 1))
	w.Size = &[2]int{45, 7}
	w.Estimate.Center = p{40, 3}
	goal := p{5, 3}
	w.Loot[goal] = game.Loot{Pocket: game.Pocket{Coins: 2}, LastSeenTurn: w.TurnNo}
	a := plan(t, w, game.DefaultConfig()).Mice[0]
	if len(a.Path) != 4 || a.Path[3] != goal || a.Path[2] != (p{4, 3}) {
		t.Fatal("last step should face the continuing descent", a)
	}
}
func TestDefendUsesTotalStandDamage(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		hp, cheese, coins, cap, balls int
		hits                          [4]int
		heal                          int
		escape                        bool
	}{
		{"skip intermediate 75", 25, 2, 0, 0, 0, [4]int{}, 2, false},
		{"75 laden", 75, 1, 2, 0, 0, [4]int{}, 1, false},
		{"75 two cheese", 75, 2, 0, 0, 0, [4]int{}, 1, false},
		{"75 save last cheese", 75, 1, 1, 0, 0, [4]int{}, 0, false},
		{"75 cap", 75, 2, 3, 1, 1, [4]int{}, 0, false},
		{"one cheese cannot survive ball", 25, 1, 2, 0, 1, [4]int{}, 0, true},
		{"two cheese survive ball", 25, 2, 2, 0, 1, [4]int{}, 2, false},
		{"one cheese saves laden 75", 75, 2, 2, 0, 1, [4]int{}, 1, false},
		{"healthy escape without waste", 100, 2, 2, 0, 1, [4]int{}, 0, true},
		{"two balls", 75, 2, 2, 0, 2, [4]int{}, 0, true},
		{"ball plus side hit", 25, 2, 2, 0, 1, [4]int{1, 0, 0, 0}, 0, true},
		{"two cheese save enemy hit", 20, 2, 2, 0, 0, [4]int{0, 1, 1, 0}, 2, false},
		{"no prophylaxis during nonlethal hit", 45, 2, 2, 0, 0, [4]int{1, 0, 0, 0}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mouse := m("m", 1, 1, tc.coins)
			mouse.HP, mouse.Facing, mouse.Equipment.Cap, mouse.Pocket.Cheese = tc.hp, game.Right, tc.cap, tc.cheese
			w := ground(30, 3, mouse)
			w.Size = &[2]int{30, 3}
			w.BallDangerHard[mouse.Position] = tc.balls
			w.DashHits = map[p][4]int{mouse.Position: tc.hits}
			w.DashDanger[mouse.Position] = tc.hits != [4]int{}
			a := plan(t, w, game.DefaultConfig()).Mice[0]
			if a.Heal != tc.heal || a.Heal > 0 && (len(a.Path) > 0 || a.Facing != "") {
				t.Fatal(a)
			}
			if tc.escape && (len(a.Path) == 0 || a.Facing != "" || slices.Contains(a.Path, mouse.Position)) {
				t.Fatal("stood in lethal sweep", a)
			}
		})
	}
}
func TestSoftBallAlternativeAndCap(t *testing.T) {
	w := ground(30, 3, m("m", 1, 1, 2))
	w.Size = &[2]int{30, 3}
	w.Estimate.Center = p{25, 1}
	w.BallDangerSoft = map[p]bool{{3, 1}: true}
	goal := p{4, 1}
	w.Loot[goal] = game.Loot{Pocket: game.Pocket{Coins: 3}, LastSeenTurn: w.TurnNo}
	path := plan(t, w, game.DefaultConfig()).Mice[0].Path
	if len(path) == 0 || path[len(path)-1] != goal || slices.Contains(path, p{3, 1}) {
		t.Fatal(path)
	}
	for x := 0; x < 30; x++ {
		for _, y := range []int{0, 2} {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Wall})
		}
	}
	// The ghost is now on the only way forward. A soft sweep can be crossed.
	w.Mice[0].Position = p{2, 1}
	path = plan(t, w, game.DefaultConfig()).Mice[0].Path
	if !slices.Contains(path, p{3, 1}) {
		t.Fatal("soft track sealed the corridor", path)
	}
	w.BallDangerHard[p{3, 1}] = 1
	if path = plan(t, w, game.DefaultConfig()).Mice[0].Path; slices.Contains(path, p{3, 1}) {
		t.Fatal(path)
	}
	w.Mice[0].Equipment.Cap = 1
	if path = plan(t, w, game.DefaultConfig()).Mice[0].Path; !slices.Contains(path, p{3, 1}) {
		t.Fatal("cap lost during validation", path)
	}
}
func TestBagDetourDependsOnBootsAndCapacity(t *testing.T) {
	w := ground(10, 1, m("m", 1, 0, 0))
	q := p{4, 0}
	w.Loot[q] = game.Loot{Bag: true, LastSeenTurn: w.TurnNo}
	d := dispatch{w: w, cfg: game.DefaultConfig()}
	mouse := w.Mice[0]
	if d.lootValue(mouse, q, 14) <= 0 || d.lootValue(mouse, q, 14.01) != 0 {
		t.Fatal("barefoot limit")
	}
	mouse.Equipment.Boots = 1
	if d.lootValue(mouse, q, 6) <= 0 || d.lootValue(mouse, q, 6.01) != 0 {
		t.Fatal("boots limit")
	}
	mouse.Equipment = game.Equipment{Boots: 1, Belt: 1, Cap: 1, Armor: 1}
	mouse.Pocket.Coins = 7
	if d.lootValue(mouse, q, 0) != 0 {
		t.Fatal("no use for bag")
	}
	mouse.Pocket.Coins--
	if d.lootValue(mouse, q, 6) <= 0 {
		t.Fatal("free coin slot")
	}
	w.BagBlocked = map[string]map[p]string{mouse.ID: {q: mouse.InventorySig()}}
	if d.lootValue(mouse, q, 0) != 0 {
		t.Fatal("repeated blocked visit")
	}
}
func TestWaveCacheKeyAndLiveCoverage(t *testing.T) {
	w := ground(200, 9, m("near", 50, 4, 1), m("second", 51, 4, 1))
	w.Size = &[2]int{201, 9}
	w.Estimate.Center = p{50, 4}
	var n FlatNav
	cfg := game.DefaultConfig()
	check := func(reuse bool) {
		t.Helper()
		gen := n.gen
		n.sync(w, cfg)
		n.wave(context.Background(), w)
		if (n.gen == gen) != reuse {
			t.Fatalf("wave generation %d -> %d, want reuse=%t", gen, n.gen, reuse)
		}
	}
	check(false)
	check(true)
	w.TurnNo++
	w.BallDangerHard[p{30, 4}] = 1
	check(true)
	if n.distance(n.index(p{176, 4})) != unreachable {
		t.Fatal("fixture needs early wave cutoff")
	}
	w.Mice[1].Position = p{176, 4}
	check(false)
	check(true)
	if n.distance(n.index(w.Mice[1].Position)) == unreachable {
		t.Fatal("teleported mouse outside field")
	}
	w.SetCell(p{48, 6}, game.Cell{Kind: game.Wall})
	check(false)
	// Explicit journal dirtiness must also prevent reuse.
	w.DirtyCells = append(w.DirtyCells, p{48, 6})
	check(false)
	w.Size = &[2]int{190, 7}
	check(false)
	if n.index(p{190, 0}) >= 0 || n.index(p{0, 7}) >= 0 || n.index(p{-1, 0}) >= 0 || n.index(p{189, 6}) < 0 {
		t.Fatal("native rectangle")
	}
	w.Confirmed = []p{{50, 4}}
	check(false)
	cfg.Weights.Bag++
	check(false)
	trap := p{60, 4}
	w.TrapsKnown[trap] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1}
	check(true)
	w.TurnNo++
	check(false)
	if n.entryCost(n.index(trap)) != floorCost+trapPenalty {
		t.Fatal("N+6 reactivation lost")
	}
	check(true)
	w.RoundID = "new"
	check(false)
}
func TestUnreachableMouseDoesNotRecall(t *testing.T) {
	w := ground(81, 1, m("near", 78, 0, 1), m("isolated", 5, 0, 1))
	w.Size = &[2]int{81, 1}
	w.Confirmed = []p{{80, 0}}
	w.SetCell(p{7, 0}, game.Cell{Kind: game.Wall})
	w.Expedition = game.Expedition{Completed: 1, Rate: 4, Score: 100, AverageTurns: 12}
	w.RoundEndAt = w.ObservedAt.Add(200 * time.Second)
	if d := plan(t, w, game.DefaultConfig()); d.Recall {
		t.Fatal(d)
	}
}

type cancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelOnCheck) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}
func TestWholeSquadFallbackBeforeAndDuringWave(t *testing.T) {
	for _, checks := range []int{1, 2} {
		w := ground(0, 0, m("a", 70, 60, 2), m("b", 71, 60, 3))
		w.Size = &[2]int{301, 201}
		w.Estimate.Center = p{150, 100}
		for _, m := range w.Mice {
			w.SetCell(m.Position, game.Cell{Kind: game.Floor})
		}
		w.BallDangerHard[p{70, 60}] = 2
		ctx, cancel := context.WithCancel(context.Background())
		c := &cancelOnCheck{ctx, cancel, checks}
		var pl Planner
		d := pl.Decide(c, w, game.DefaultConfig())
		cancel()
		clean, notes := rules.ValidateAndSanitize(w, d)
		if len(clean.Mice) != 2 || len(notes) != 0 || len(clean.Mice[0].Path) == 0 || pl.nav.cached {
			t.Fatal(checks, clean, notes)
		}
		if checks == 1 && pl.nav.gen != 0 || checks == 2 && pl.nav.gen == 0 {
			t.Fatal("timeout at wrong stage", checks, pl.nav.gen)
		}
		d = pl.Decide(context.Background(), w, game.DefaultConfig())
		if !pl.nav.cached || len(d.Mice) != 2 {
			t.Fatal("partial wave retained")
		}
	}
}

func TestPersistentHardSweepHasKnownFloorBypass(t *testing.T) {
	mouse := m("m", 10, 6, 4)
	mouse.Speed = 3
	w := ground(39, 9, mouse)
	w.Size = &[2]int{39, 9}
	w.Estimate.Center = p{35, 6}
	w.Confirmed = []p{{35, 6}}
	for q := range w.Grid {
		if q[1] != 6 && !(q[1] == 1 && q[0] >= 5 && q[0] <= 19) && !((q[0] == 5 || q[0] == 19) && q[1] >= 1 && q[1] <= 6) {
			w.SetCell(q, game.Cell{Kind: game.Wall})
		}
	}
	w.BallDangerHard[p{12, 6}] = 1
	var planner Planner
	for range 30 {
		d := planner.Decide(context.Background(), w, game.DefaultConfig())
		path := d.Mice[0].Path
		if len(path) == 0 || slices.Contains(path, p{12, 6}) {
			t.Fatal("missed known bypass", w.Mice[0], d)
		}
		end := path[len(path)-1]
		if end == w.Confirmed[0] {
			return
		}
		w.Mice[0].Position = end
		w.Visits[end] = w.TurnNo
		w.TurnNo++
	}
	t.Fatal("oscillated on the near side of the sweep", w.Mice[0].Position)
}

func TestEscapeIntoSurvivableDashWhenOtherLandingsLethal(t *testing.T) {
	mouse := m("m", 2, 0, 2)
	mouse.Facing, mouse.HP, mouse.Speed, mouse.Pocket.Cheese = game.Up, 25, 1, 1
	w := ground(5, 1, mouse)
	w.Size = &[2]int{5, 1}
	w.BallDangerHard[mouse.Position] = 2
	w.DashDanger[p{1, 0}], w.DashDanger[p{3, 0}] = true, true
	w.DashHits = map[p][4]int{{1, 0}: {0, 1, 0, 0}, {3, 0}: {0, 1, 0, 0}}
	// Stepping left faces the attacker for 20 damage. Stepping right takes 50.
	for _, deadline := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if deadline {
			cancel()
		}
		d := new(Planner).Decide(ctx, w, game.DefaultConfig())
		cancel()
		if a := d.Mice[0]; a.Heal != 0 || a.Facing != "" || !slices.Equal(a.Path, []p{{1, 0}}) {
			t.Fatal(deadline, a)
		}
	}
}

// Upper bound for the last-direction proxy: include all candidate comparisons
// and path reconstruction for five seven-step runners on unobstructed floor.
func BenchmarkKnownPrefixFiveMice(b *testing.B) {
	w := ground(100, 61, m("a", 20, 20, 1), m("b", 25, 22, 3), m("c", 30, 24, 3), m("d", 35, 26, 1), m("e", 40, 28, 1))
	w.Size = &[2]int{100, 61}
	cfg := game.DefaultConfig()
	var n FlatNav
	n.sync(w, cfg)
	n.wave(context.Background(), w)
	d := dispatch{w: w, cfg: cfg, nav: &n, bypass: new(localSearch), ends: map[p]string{}}
	for i := range w.Mice {
		w.Mice[i].Speed = 7
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i, mouse := range w.Mice {
			j := job{mouse: mouse, target: w.Estimate.Center}
			path := d.gradient(&j, i)
			if len(path) != 7 {
				b.Fatal(path)
			}
			if i == 0 {
				d.leader = path
			}
		}
	}
}

func TestEqualLengthRoutePrefersFewerSoftCrossings(t *testing.T) {
	w := ground(5, 5, m("m", 1, 1, 2))
	w.Size = &[2]int{5, 5}
	w.BallDangerSoft = map[p]bool{{2, 1}: true, {3, 1}: true, {3, 3}: true}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	var s localSearch
	s.build(&n, w.Mice[0], 5, false, false)
	goal := p{3, 3}
	path := s.path(goal, 5)
	if len(path) != 4 || s.softSteps[s.slot(goal)] != 1 || slices.Contains(path, p{2, 1}) || slices.Contains(path, p{3, 1}) {
		t.Fatal(path)
	}
}

// Charge the facing proxy for every possible end and incoming direction at
// speed seven, including candidates that the real score prunes without a ray.
func BenchmarkForwardViewFiveMice(b *testing.B) {
	w := ground(101, 81, m("a", 25, 23, 1), m("b", 30, 25, 2), m("c", 35, 27, 0), m("d", 40, 29, 2), m("e", 45, 31, 1))
	w.Size = &[2]int{101, 81}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	n.wave(context.Background(), w)
	type candidate struct{ end, delta, side int }
	var candidates []candidate
	offsets := [4]int{-n.stride, 1, n.stride, -1}
	for _, mouse := range w.Mice {
		for x := -6; x <= 6; x++ {
			for y := -6; y <= 6; y++ {
				pred := mouse.Position.Add(p{x, y})
				if pred.Dist(mouse.Position) > 6 {
					continue
				}
				for dir, delta := range offsets {
					candidates = append(candidates, candidate{n.index(pred) + delta, delta, offsets[(dir+1)%4]})
				}
			}
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		total := 0
		for _, c := range candidates {
			bonus, _ := n.forwardView(c.end, c.delta, c.side, n.distance(c.end+c.delta) < n.distance(c.end))
			total += bonus
		}
		if total == 0 {
			b.Fatal("expected downhill facings")
		}
	}
}
