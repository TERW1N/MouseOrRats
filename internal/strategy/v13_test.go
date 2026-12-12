package strategy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/runner"
	"datsescape/internal/world"
)

// Replay feeds only the recorded prefix and the original accepted moves into
// the tracker. The frame under test has no access to the following arena.
func atRecordedTurn(t *testing.T, file string, turn int, check func(*game.World, game.Config)) {
	t.Helper()
	f, err := os.Open("../../logs/" + file + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg := game.ConfigFile{Path: "../../configs/bot.json"}
	if err := cfg.Reload(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := false
	replay := replayDecision(func(w *game.World, c game.Config) game.TickDecision {
		if w.TurnNo == turn {
			seen = true
			check(w, c)
			cancel()
		}
		return game.TickDecision{}
	})
	if err := runner.Replay(ctx, f, io.Discard, replay, cfg.Value); !errors.Is(err, context.Canceled) || !seen {
		t.Fatal(turn, err)
	}
}

const early18532 = "18532-230dd9_20261212T001502.888380000Z"
const late18532 = "18532-230dd9_20261212T002439.318732000Z"

func Test18532T172KnownMacroDetour(t *testing.T) {
	atRecordedTurn(t, early18532, 172, func(w *game.World, c game.Config) {
		m := w.Mice[0]
		if len(w.Mice) != 1 || m.Position != (p{224, 541}) || m.Pocket.Coins != 7 {
			t.Fatal(w.Mice)
		}
		var pl Planner
		pl.syncRoutes(w)
		pl.routes[m.ID].escapeUntil = w.TurnNo + 9
		// Warm the same field as the preceding turns of live play.
		pl.nav.sync(w, phaseConfig(w, c))
		pl.nav.wave(context.Background(), w)
		// A host scheduling pause can consume the time slice before the
		// lone courier gets a single expansion. The observed detour still
		// fits into one tick's bounded floor search.
		var paused macroSearch
		paused.start(&pl.nav, &job{mouse: m, route: pl.routes[m.ID]}, nil)
		budget := macroMaxExpansionsPerTurn
		if !paused.expand(context.Background(), &pl.nav, m, &budget, time.Time{}) || paused.head > macroSoloCourierBatch {
			t.Fatal("single courier abandoned a reachable detour after preemption", paused.head)
		}
		d := pl.Decide(context.Background(), w, c)
		r := pl.routes[m.ID]
		path := d.Mice[0].Path
		if d.Recall || d.Goals[m.ID].Mode != "macro courier" || r.escapeUntil != 0 || len(r.macroPath) != 85 || r.macroGoal != (p{247, 532}) || len(path) == 0 {
			t.Fatalf("goal %+v macro %v steps %d recall %v path %v", d.Goals, r.macroGoal, len(r.macroPath)-1, d.Recall, path)
		}
		last := m.Position
		for _, q := range r.macroPath[1:] {
			if q.Dist(last) != 1 || w.Grid[q].Kind != game.Floor || w.Hazard(q, 0) || w.CautionAt(q) {
				t.Fatal("unsafe macro edge", last, q)
			}
			last = q
		}
		goal := d.Goals[m.ID].Target
		if !slices.Contains(r.macroPath, goal) || goal != (p{224, 548}) || pl.local[0].steps(goal) != m.Speed || path[len(path)-1] != goal {
			t.Fatal(goal, path)
		}
		for _, q := range path {
			if q[0] < 224 || w.Grid[q].Kind != game.Floor {
				t.Fatal("western detour or fog", q)
			}
		}
		// Follow three accepted commands on the frozen observed floor. The
		// detour initially increases radius, but the walking distance falls.
		for step := range 3 {
			oldRem := r.macroRem
			w.LastAccepted = d.Command
			w.Mice[0].Position = path[len(path)-1]
			w.TurnNo++
			r.escapeUntil = w.TurnNo + 9
			d = pl.Decide(context.Background(), w, c)
			path = d.Mice[0].Path
			if step == 0 && (oldRem != 84 || r.macroRem != 77) {
				t.Fatalf("T172 known route: %d -> %d, want 84 -> 77", oldRem, r.macroRem)
			}
			if len(path) == 0 || r.macroRem >= oldRem || r.macroGoal != (p{247, 532}) || d.Goals[m.ID].Mode != "macro courier" || r.escapeUntil != 0 {
				t.Fatalf("lost descending route: %v -> %v, %+v", oldRem, r.macroRem, d.Goals)
			}
		}
		c.EnableMacroNav = false
		if alt := pl.Decide(context.Background(), w, c); alt.Goals[m.ID].Mode == "macro courier" || alt.Recall {
			t.Fatal(alt)
		}
	})
}

func TestFrontierViewTier(t *testing.T) {
	for _, tier := range []int{-2, -1, 0, 1, 2, lethalDashTier - 1, lethalDashTier, lethalDashTier + 1} {
		want := tier
		if tier > 0 && tier < lethalDashTier {
			want = 0
		}
		if viewTier(tier, true) != want || viewTier(tier, false) != tier {
			t.Fatal(tier)
		}
	}
}

func Test18532T471LateLogCourierSurvives(t *testing.T) {
	atRecordedTurn(t, late18532, 471, func(w *game.World, c game.Config) {
		m, q := w.Mice[0], p{240, 439}
		if m.Position != (p{240, 436}) || m.HP != 25 || m.Pocket.Coins != 7 {
			t.Fatal(m)
		}
		if _, ok := w.TrapsKnown[q]; ok || !w.CautionDanger(m, q) {
			t.Fatal("expected still-missing log", w.TrapsKnown[q], w.TempTrapCaution[q])
		}
		for _, confirmed := range []bool{false, true} {
			if confirmed {
				w.TrapsKnown[q] = game.Trap{Type: "hatch", ActiveAgainTurn: 471}
				delete(w.TempTrapCaution, q)
				w.MarkNavDirty(q)
			}
			d := plan(t, w, c)
			path := d.Mice[0].Path
			if d.Recall || len(path) == 0 || slices.Contains(path, q) {
				t.Fatal("entered lethal hatch", confirmed, path)
			}
			hp := m.HP - game.BallDamage(w.BallContacts(m.Position, path), m.Equipment.Cap)
			for _, step := range path {
				if tr := w.TrapsKnown[step]; tr.Type == "hatch" && tr.ActiveAgainTurn <= 471 {
					hp -= 50
				}
			}
			if hp <= 0 {
				t.Fatal("lethal validated prefix", path)
			}
		}
	})
}

func Test18529T832DoorBorn(t *testing.T) {
	atRecordedTurn(t, "18529-a773f4_20261211T231530.045902000Z", 832, func(w *game.World, c game.Config) {
		door := p{367, 805}
		idx := slices.IndexFunc(w.Mice, func(m game.Mouse) bool { return m.Position == door })
		actual := plan(t, w, c)
		if idx < 0 {
			t.Fatal("no mouse born in recorded doorway")
		}
		move := slices.IndexFunc(actual.Mice, func(a game.MouseAction) bool { return a.ID == w.Mice[idx].ID })
		if move < 0 || len(actual.Mice[move].Path) == 0 {
			t.Fatal("missing recorded exit", actual.Goals)
		}
		actualPath := actual.Mice[move].Path
		if actualPath[0] != (p{367, 804}) || actualPath[len(actualPath)-1] != (p{370, 803}) {
			t.Fatal("recorded birth", w.MouseSpawn[w.Mice[idx].ID], actualPath)
		}
		// Reflect the entire observed room inside the real map bounds and reverse wire order.
		for _, sign := range []int{1, -1} {
			flip := func(q p) p {
				if sign < 0 {
					return p{q[0], w.MapSize()[1] - 1 - q[1]}
				}
				return q
			}
			for _, reversed := range []bool{false, true} {
				// The recorded floor and spawn cohort suffice to reconstruct
				// this decision independently of any distant historical loot.
				copy := game.World{Snapshot: game.Snapshot{Size: w.Size, RoundID: w.RoundID, TurnNo: w.TurnNo}, Estimate: w.Estimate}
				copy.Estimate.Center = flip(w.Estimate.Center)
				copy.Grid = make(game.Grid)
				for q, cell := range w.Grid {
					copy.Grid[flip(q)] = cell
				}
				copy.MouseSpawn = make(map[string]game.SpawnState)
				copy.MouseSpawnStart = make(map[string]p)
				copy.MouseSpawnGroup = make(map[string]int)
				copy.SpawnDoors = nil
				copy.Mice = slices.Clone(w.Mice)
				if reversed {
					slices.Reverse(copy.Mice)
				}
				for i := range copy.Mice {
					m := &copy.Mice[i]
					m.Position = flip(m.Position)
					if sign < 0 {
						if m.Facing == game.Up {
							m.Facing = game.Down
						} else if m.Facing == game.Down {
							m.Facing = game.Up
						}
					}
					// These five positions are the simultaneous verified birth.
					copy.MouseSpawn[m.ID] = game.SpawnInside
					copy.MouseSpawnStart[m.ID] = m.Position
					copy.MouseSpawnGroup[m.ID] = 1
					copy.Grid[m.Position] = game.Cell{Kind: game.Spawn, SpawnGroup: 1}
				}
				var mouse game.Mouse
				for _, m := range copy.Mice {
					if m.Position == flip(door) {
						mouse = m
					}
				}
				steps := copy.StepsFor(mouse)
				crossed := false
				from := flip(door)
				for _, point := range []p{{367, 804}, {367, 803}, {368, 803}, {369, 803}, {370, 803}} {
					q := flip(point)
					if !steps.CanStep(from, q, crossed) {
						t.Fatal(sign, reversed, from, q)
					}
					crossed = crossed || steps.OutsideAt(q)
					from = q
				}
				if !crossed || steps.CanStep(flip(p{367, 804}), flip(door), crossed) {
					t.Fatal("uncertified door", sign, reversed)
				}
				d := plan(t, &copy, c)
				idx := slices.IndexFunc(d.Mice, func(a game.MouseAction) bool { return a.ID == mouse.ID })
				if idx < 0 {
					t.Fatal("missing door-born mouse", sign, reversed)
				}
				path := d.Mice[idx].Path
				if len(path) == 0 || path[0] != flip(p{367, 804}) || path[len(path)-1] != flip(p{370, 803}) {
					t.Fatal(sign, reversed, path)
				}
			}
		}
	})
}

func TestDashNowNextAndImmediateBank(t *testing.T) {
	for _, imm := range []int{0, 1, 2} {
		for _, cool := range []int{0, 1} {
			mouse := m("courier", 5, 5, 1)
			mouse.HP = 20
			mouse.Speed = 1
			mouse.ImmunityTurns = imm
			mouse.Facing = game.Right
			w := ground(13, 9, mouse)
			w.Size = &[2]int{13, 9}
			e := m("enemy", 2, 5, 0)
			e.Facing = game.Right
			e.DashCooldown = cool
			w.Enemy = []game.EnemyMouse{{Mouse: e}}
			world.ProjectDashes(w)
			pos := mouse.Position
			goal := p{6, 5}
			d := dispatch{w: w, cfg: game.DefaultConfig()}
			hard := d.dashDamage(mouse, goal, game.Right)
			if (hard > 0) != (imm <= 1 && cool == 0) || d.softDash(mouse, goal) != (imm <= 1 && cool == 1) {
				t.Fatal(imm, cool, hard)
			}
			mouse.HP, mouse.Pocket.Cheese = 60, 1
			// Two ready hits kill this facing now. Armour and next-turn
			// cooldowns cannot turn a future hit into a current heal.
			hits := w.DashHits[pos]
			for i := range hits {
				if hits[i] > 0 {
					hits = [4]int{0, 1, 1, 0}
					break
				}
			}
			w.DashHits[pos] = hits
			action, mode := d.defense(mouse, false)
			if (action.Heal == 1 && mode == "heal") != (imm == 0 && cool == 0) {
				t.Fatal(imm, cool, action, mode)
			}
			mouse.HP = 20
			w.Confirmed = []p{goal}
			w.Grid[goal] = game.Cell{Kind: game.ExitConfirmed}
			// Put the current position just outside the strike but leave the exit exposed.
			delete(w.DashHits, pos)
			delete(w.DashDanger, pos)
			w.Mice[0] = mouse
			bank := plan(t, w, game.DefaultConfig())
			if !slices.Equal(bank.Mice[0].Path, []p{goal}) || bank.Goals[mouse.ID].Mode != "exit" {
				t.Fatal("failed to bank", imm, cool, bank)
			}
		}
	}
}

func TestV13RecallGates(t *testing.T) {
	cfg := game.DefaultConfig()
	mouse := m("tail", 5, 5, 0)
	w := ground(151, 9, mouse)
	w.Size = &[2]int{151, 9}
	w.RoundEndAt = w.ObservedAt.Add(400 * time.Second)
	w.Expedition.Number = 1
	exit := p{145, 5}
	w.Confirmed = []p{exit}
	w.Grid[exit] = game.Cell{Kind: game.ExitConfirmed}
	if !plan(t, w, cfg).Recall {
		t.Fatal("first trip tail after exit")
	}
	cfg.EnableTrip1PostExitRecall = false
	if plan(t, w, cfg).Recall {
		t.Fatal("disabled")
	}
	w.Confirmed = nil
	w.Grid[exit] = game.Cell{Kind: game.Floor}
	var pl Planner
	for i := 0; i <= 60; i++ {
		w.TurnNo = 200 + i
		if got := pl.Decide(context.Background(), w, cfg).Recall; got != (i == 60) {
			t.Fatal(i, got)
		}
	}
	w.TurnNo += 2
	if pl.Decide(context.Background(), w, cfg).Recall || pl.routes[mouse.ID].progressTurn != w.TurnNo {
		t.Fatal("network gap retained stale progress")
	}
	atRecordedTurn(t, "18531-a8b623_20261211T235232.007269000Z", 321, func(w *game.World, c game.Config) {
		if len(w.Mice) != 1 || w.Mice[0].Pocket.Coins != 7 || math.Abs(radial(w.Mice[0].Position, p{411, 411})-31.8) > 0.1 || plan(t, w, c).Recall {
			t.Fatal(w.Mice)
		}
	})
}

func BenchmarkMacroBFS911(b *testing.B) {
	w := ground(0, 0, m("a", 264, 455, 0))
	w.Size = &[2]int{911, 911}
	w.Estimate.Center = p{455, 455}
	for x := 260; x < 400; x++ {
		for y := 420; y < 490; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	n.wave(context.Background(), w)
	j := job{mouse: w.Mice[0], route: new(routeState)}
	var search macroSearch
	search.start(&n, &j, nil)
	ctx := context.Background()
	var deadline time.Time
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		search.start(&n, &j, nil)
		budget := macroMaxExpansionsPerTurn
		deadline = time.Now().Add(macroPlanDeadline)
		search.expand(ctx, &n, j.mouse, &budget, deadline)
		if budget > macroMaxExpansionsPerTurn-100 {
			b.Fatal("benchmark did not expand the known floor")
		}
	}
}

func Test18531BagApproachesAnd18532MaskedPickup(t *testing.T) {
	q := p{376, 363}
	cfg := game.ConfigFile{Path: "../../configs/bot.json"}
	if err := cfg.Reload(); err != nil {
		t.Fatal(err)
	}
	cfg.Value.EnableMacroNav = false // Isolate bag attribution from the choice of scout.
	f, err := os.Open("../../logs/18531-a8b623_20261211T235232.007269000Z.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var pl Planner
	blocked := false
	err = runner.Replay(ctx, f, io.Discard, replayDecision(func(w *game.World, c game.Config) game.TickDecision {
		if w.TurnNo < 625 {
			return game.TickDecision{}
		}
		d := pl.Decide(context.Background(), w, c)
		m := w.Mice[0]
		if r := pl.routes[m.ID]; r.lootAttempts[q].deferUntil > w.TurnNo || w.BagBlocked[m.ID][q] == m.InventorySig() {
			blocked = true
			if d.Goals[m.ID].Mode == "loot" && d.Goals[m.ID].Target == q {
				t.Fatal("claimed a deferred approach or a confirmed residue")
			}
		}
		if w.TurnNo == 631 {
			cancel()
		}
		return d
	}), cfg.Value)
	if !errors.Is(err, context.Canceled) || !blocked {
		t.Fatal("bag never blocked", err)
	}
	atRecordedTurn(t, late18532, 806, func(w *game.World, c game.Config) {
		target := p{711, 272}
		found := false
		for _, m := range w.Mice {
			if m.Position == (p{712, 276}) {
				d := dispatch{cfg: c, w: w}
				l := w.Loot[target]
				if !l.HiddenBag || !unknownBag(l) || d.lootValue(m, target, 2) <= 0 || w.BagBlocked[m.ID][target] != "" {
					t.Fatal(l)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("missing shopper")
		}
	})
}

func Test18532T655SecondWoundedAvoidsAlliedSoftSweep(t *testing.T) {
	// Adjacent cells in one predicted sweep are dangerous even when two
	// different loot assignments have noncolliding endpoints.
	a, b := m("first", 1, 1, 0), m("second", 1, 2, 0)
	// The first mouse can survive a hit and reserve the sweep.
	// A wounded first mouse now avoids it even without a reservation.
	a.HP, b.HP = 100, 50
	a.Speed, b.Speed = 2, 2
	w := ground(13, 6, a, b)
	w.Size = &[2]int{13, 6}
	w.BallDangerSoft = map[p]bool{{2, 1}: true, {2, 2}: true}
	cfg := game.DefaultConfig()
	var nav FlatNav
	nav.sync(w, cfg)
	nav.wave(context.Background(), w)
	d := dispatch{cfg: cfg, w: w, nav: &nav, bypass: new(localSearch), ends: map[p]string{a.Position: a.ID, b.Position: b.ID}, targets: map[p]bool{}, result: game.TickDecision{Goals: map[string]game.Goal{}}}
	for _, m := range w.Mice {
		j := job{mouse: m, route: new(routeState), search: new(localSearch)}
		j.search.build(&nav, m, localRadius, false, false)
		j.mode, j.target = "loot", m.Position.Add(p{2, 0})
		d.jobs = append(d.jobs, j)
	}
	// The first mouse has a legal prefix crossing the soft zone.
	d.move(0)
	if path := d.jobs[0].action.Path; !slices.Contains(path, p{2, 1}) || !d.sharedSoft[p{2, 2}] {
		t.Fatal("first mouse did not reserve the sweep", path, d.sharedSoft)
	}
	d.move(1)
	path := d.jobs[1].action.Path
	if len(path) == 0 || slices.ContainsFunc(path, func(q p) bool { return w.BallDangerSoft[q] }) {
		t.Fatal("second mouse entered same sweep", path)
	}
}

func TestEscortKeepsOneCheese(t *testing.T) {
	scout := m("scout", 14, 5, 0)
	courier := m("courier", 7, 5, 5)
	courier.Pocket.Cheese = 1
	w := ground(101, 11, scout, courier)
	w.Size = &[2]int{101, 11}
	w.OwnSafe = map[p]bool{}
	for x := 7; x <= 13; x++ {
		w.OwnSafe[p{x, 5}] = true
	}
	d := plan(t, w, game.DefaultConfig())
	if d.Goals[courier.ID].Mode != "follow scout" || !w.OwnSafe[d.Goals[courier.ID].Target] {
		t.Fatal(d.Goals)
	}
}

func TestMacroResumeSharedBudgetAndFrontierSeparation(t *testing.T) {
	a, b := m("a", 10, 50, 0), m("b", 10, 51, 0)
	w := ground(0, 0, a, b)
	w.Size = &[2]int{201, 151}
	w.Estimate.Center = p{160, 50}
	for y := 30; y <= 70; y++ {
		for x := 9; x <= 11; x++ {
			w.Grid[p{x, y}] = game.Cell{Kind: game.Floor}
		}
	}
	for x := 11; x <= 90; x++ {
		for _, y := range []int{30, 70} {
			w.Grid[p{x, y}] = game.Cell{Kind: game.Floor}
		}
	}
	cfg := game.DefaultConfig()
	var pl Planner
	pl.nav.sync(w, cfg)
	pl.nav.wave(context.Background(), w)
	var d game.TickDecision
	var r1, r2 *routeState
	for range 6 {
		d = pl.Decide(context.Background(), w, cfg)
		r1, r2 = pl.routes[a.ID], pl.routes[b.ID]
		if len(r1.macroPath) > 0 && len(r2.macroPath) > 0 {
			break
		}
		w.TurnNo++
	}
	if !r1.wasScout || !r2.wasScout || len(r1.macroPath) == 0 || len(r2.macroPath) == 0 || r1.macroGoal.Dist(r2.macroGoal) < 25 {
		t.Fatal(r1.macroGoal, r2.macroGoal, d.Goals)
	}
	j := job{mouse: a, route: r1}
	s := new(macroSearch)
	s.start(&pl.nav, &j, nil)
	budget := 2
	deadline := time.Now().Add(time.Minute)
	if s.expand(context.Background(), &pl.nav, a, &budget, deadline) || budget != 0 || s.head != 2 {
		t.Fatal("budget ignored")
	}
	gen := s.gen
	w.TurnNo++
	budget = macroMaxExpansionsPerTurn
	if !s.expand(context.Background(), &pl.nav, a, &budget, deadline) || s.gen != gen || s.best < 0 {
		t.Fatal("tree did not resume")
	}
	w.Confirmed = []p{{89, 30}}
	pl.Decide(context.Background(), w, cfg)
	if len(r1.macroPath)+len(r2.macroPath) > 0 || r1.macroGoal != (p{}) || r2.macroGoal != (p{}) || pl.macro[0].owner != nil || pl.macro[1].owner != nil {
		t.Fatal("frontier survived exit confirmation")
	}
}

func TestMacroPreemptionPreservesBoundedProgress(t *testing.T) {
	mouse := m("scout", 50, 50, 0)
	w := ground(0, 0, mouse)
	w.Size = &[2]int{101, 101}
	for x := 25; x <= 75; x++ {
		for y := 25; y <= 75; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
	}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	j := job{mouse: mouse, route: new(routeState)}
	var s macroSearch
	s.start(&n, &j, nil)
	stale := time.Now().Add(-time.Second)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	budget := 2 * macroFirstBatch
	if s.expand(canceled, &n, mouse, &budget, stale) || s.head != 0 || budget != 2*macroFirstBatch {
		t.Fatal("canceled search consumed nodes")
	}
	if s.expand(context.Background(), &n, mouse, &budget, stale) || s.head != macroFirstBatch || budget != macroFirstBatch {
		t.Fatal("soft deadline failed to yield after one batch", s.head, budget)
	}
	budget = 9
	if s.expand(context.Background(), &n, mouse, &budget, stale) || s.head != macroFirstBatch+9 || budget != 0 {
		t.Fatal("resumed search exceeded the shared budget", s.head, budget)
	}
}

func TestRecorded18532T655SharedPatrol(t *testing.T) {
	atRecordedTurn(t, late18532, 655, func(w *game.World, cfg game.Config) {
		if len(w.Mice) != 5 || len(w.BallDangerSoft) == 0 {
			t.Fatal("missing recorded patrol", w.Mice, w.BallDangerSoft)
		}
		d := plan(t, w, cfg)
		// The four uncovered, injured mice are clustered at the corner of
		// the same corridor. Check whole connected uncertainty regions.
		occupied := map[p]bool{}
		for _, a := range d.Mice {
			var mouse game.Mouse
			for _, m := range w.Mice {
				if m.ID == a.ID {
					mouse = m
					break
				}
			}
			path := a.Path
			if len(path) == 0 {
				path = []p{mouse.Position}
			}
			if mouse.HP <= 75 && mouse.Equipment.Cap == 0 && slices.ContainsFunc(path, func(q p) bool { return occupied[q] }) {
				t.Fatal("second vulnerable mouse entered an occupied patrol", mouse.ID, path)
			}
			queue := []p{}
			add := func(q p) {
				if w.BallDangerSoft[q] && !occupied[q] {
					occupied[q] = true
					queue = append(queue, q)
				}
			}
			for _, q := range path {
				add(q)
			}
			for i := 0; i < len(queue); i++ {
				for _, dir := range game.Directions {
					add(queue[i].Add(dir.Delta()))
				}
			}
		}
	})
}

func TestBankNowWoundedCargoThresholds(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		steps, coins, hp, cap           int
		tail, threatened, enabled, bank bool
	}{
		{"two coins fifteen turns", 75, 2, 50, 0, false, false, true, true},
		{"two coins beyond fifteen", 80, 2, 50, 0, false, false, true, false},
		{"healthy collector", 60, 2, 75, 0, false, false, true, false},
		{"protected collector", 60, 2, 50, 1, false, false, true, false},
		{"empty capacity threshold unchanged without flag", 60, 2, 50, 0, false, false, false, false},
		{"one coin on tail", 55, 1, 50, 0, true, false, true, true},
		{"one coin with nearby threat", 30, 1, 50, 0, false, true, true, true},
		{"one coin with no threat", 30, 1, 50, 0, false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			courier := m("courier", 10, 30, tc.coins)
			courier.HP, courier.Equipment.Cap = tc.hp, tc.cap
			mice := []game.Mouse{courier}
			if !tc.tail {
				mice = append(mice, m("ally-a", 17, 33, 0), m("ally-b", 17, 36, 0))
			}
			w := ground(201, 61, mice...)
			w.Size = &[2]int{201, 61}
			w.RoundEndAt = w.ObservedAt.Add(600 * time.Second)
			q := courier.Position.Add(p{tc.steps, 0})
			w.Confirmed = []p{q}
			w.Grid[q] = game.Cell{Kind: game.ExitConfirmed}
			if tc.threatened {
				w.DashNextSoft = map[p]bool{courier.Position: true}
			}
			cfg := game.DefaultConfig()
			cfg.EnableBankNow = tc.enabled
			out := plan(t, w, cfg)
			mode := out.Goals[courier.ID].Mode
			if got := mode == "exit" || mode == "check candidate"; got != tc.bank {
				t.Fatal(mode, out.Goals[courier.ID])
			}
		})
	}
}

func TestFallbackSoftDashCanCrossToSafeLanding(t *testing.T) {
	mouse := m("runner", 0, 0, 2)
	mouse.Speed = 2
	w := ground(3, 1, mouse)
	w.Size = &[2]int{3, 1}
	w.DashNextSoft = map[p]bool{{1, 0}: true}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	d := new(Planner).Decide(cancelled, w, game.DefaultConfig())
	if len(d.Mice) != 1 || !slices.Equal(d.Mice[0].Path, []p{{1, 0}, {2, 0}}) {
		t.Fatal(d)
	}
}

func TestLethalHoldCanUseOnlyRemainingUncertainSweep(t *testing.T) {
	mouse := m("runner", 0, 0, 1)
	mouse.HP = 50
	mouse.Speed = 2
	w := ground(3, 1, mouse)
	w.Size = &[2]int{3, 1}
	w.TrapsKnown[mouse.Position] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo}
	d := dispatch{w: w, cfg: game.DefaultConfig(), sharedSoft: map[p]bool{{1, 0}: true}}
	if path := d.escapePath(mouse, nil); len(path) == 0 || path[0] != (p{1, 0}) {
		t.Fatal(path)
	}
	w.BallDangerHard[p{1, 0}] = 1
	if path := d.escapePath(mouse, nil); len(path) > 0 {
		t.Fatal("relaxed confirmed hazard", path)
	}
}

func TestNearestHealthyEmptyScoutTakesVacantSlot(t *testing.T) {
	loaded, empty, injured := m("loaded", 10, 40, 1), m("empty", 47, 40, 0), m("injured", 9, 40, 0)
	injured.HP = 50
	w := ground(0, 0, loaded, empty, injured)
	w.Size = &[2]int{201, 81}
	for x := 8; x < 90; x++ {
		for y := 39; y <= 41; y++ {
			w.Grid[p{x, y}] = game.Cell{Kind: game.Floor}
		}
	}
	cfg := game.DefaultConfig()
	cfg.EnableDualScout = false
	var pl Planner
	pl.nav.sync(w, cfg)
	pl.nav.wave(context.Background(), w)
	slot := &pl.macro[0]
	slot.lastRound, slot.lastTrip, slot.lastTurn, slot.lastID, slot.lastLeader = w.RoundID, w.Expedition.Number, w.TurnNo-1, "fallen", p{10, 40}
	d := pl.Decide(context.Background(), w, cfg)
	if !pl.routes[empty.ID].wasScout || pl.routes[loaded.ID].wasScout || pl.routes[injured.ID].wasScout {
		t.Fatal("vacant role was not transferred immediately", d.Goals)
	}
	// The corridor contains 246 floor cells. The incoming scout keeps its
	// slot while the shared budget carries the remaining search forward.
	if d.Goals[empty.ID].Mode != "macro scout" {
		if slot.owner != pl.routes[empty.ID] || slot.head != cfg.MacroSquadBudget {
			t.Fatal("pending search does not belong to the incoming scout", slot.head)
		}
		w.TurnNo++
		d = pl.Decide(context.Background(), w, cfg)
	}
	if d.Goals[empty.ID].Mode != "macro scout" || len(pl.routes[empty.ID].macroPath) == 0 || !pl.routes[empty.ID].wasScout {
		t.Fatal(d.Goals)
	}
}

// V1.2.6, live-hard seed 47, our-0: both positions and the expedition
// counters are from the captured arena and tick summary at T120.
func TestSeed47TripOneTailKeepsItsActualCoin(t *testing.T) {
	data, err := os.ReadFile("../../testdata/seed47_t120.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Arena      game.Snapshot
		Confirmed  []p
		Expedition game.Expedition
	}
	if err = json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if f.Arena.TurnNo != 120 || len(f.Arena.Mice) != 1 || f.Arena.Mice[0].Pocket.Coins != 1 || f.Expedition.Completed != 0 || f.Expedition.Evacuated != 2 {
		t.Fatal(f.Expedition, f.Arena.Mice)
	}
	for _, coins := range []int{1, 0} {
		var tr world.Tracker
		if !tr.SeedExit(f.Arena.RoundID, f.Arena.MapSize(), f.Confirmed) {
			t.Fatal(f.Confirmed)
		}
		s := f.Arena
		s.Mice = slices.Clone(s.Mice)
		s.Mice[0].Pocket.Coins = coins
		now := time.Unix(180, 0)
		tr.Update(s, now, now.Add(780*1500*time.Millisecond), game.DefaultConfig())
		tr.World.Expedition = f.Expedition
		if d := plan(t, &tr.World, game.DefaultConfig()); d.Recall != (coins == 0) {
			t.Fatal(coins, d.Goals)
		}
	}
}
