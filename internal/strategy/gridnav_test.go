package strategy

import (
	"context"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/world"
)

func TestReverseFieldDetourAndTrapEntrance(t *testing.T) {
	w := ground(41, 21, m("carrier", 10, 12, 1))
	w.Estimate.Center = p{35, 12}
	// A sealed six-step side corridor has the same entrance and exit.
	for q := range w.Grid {
		if !(q[1] == 12 && q[0] >= 1 && q[0] <= 39 || q[0] == 10 && q[1] >= 6 && q[1] <= 12) {
			w.SetCell(q, game.Cell{Kind: game.Wall})
		}
	}
	coin := p{10, 6}
	w.Loot[coin] = game.Loot{Pocket: game.Pocket{Coins: 1}, LastSeenTurn: w.TurnNo}
	cfg := game.DefaultConfig()
	planner := new(Planner)
	d := planner.Decide(context.Background(), w, cfg)
	j := job{mouse: w.Mice[0], search: &planner.local[0]}
	dispatcher := dispatch{w: w, cfg: cfg, nav: &planner.nav}
	if detour, ok := dispatcher.detour(&j, coin); !ok || detour != 12 || d.Goals["carrier"].Mode == "loot" {
		t.Fatal(detour, ok, d.Goals)
	}
	w.Loot[coin] = game.Loot{Equipment: game.Equipment{Boots: 1}, LastSeenTurn: w.TurnNo}
	if got := planner.Decide(context.Background(), w, cfg); got.Goals["carrier"].Target != coin {
		t.Fatal("boots detour", got.Goals)
	}
	delete(w.Loot, coin)
	trap := p{20, 12}
	w.TrapsKnown[trap] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo}
	w.MarkNavDirty(trap)
	d = planner.Decide(context.Background(), w, cfg)
	n := &planner.nav
	before, on := n.distance(n.index(p{19, 12})), n.distance(n.index(trap))
	if before == unreachable || before-on != 310 || len(d.Mice[0].Path) != w.Mice[0].Speed {
		t.Fatal("entry cost or far trap stopped forward progress", before, on, d.Mice)
	}
	// Drawing a ball over the distant corridor changes only this turn's safety.
	w.BallDangerHard[p{18, 12}] = 1
	planner.Decide(context.Background(), w, cfg)
	if n.distance(n.index(p{19, 12})) != before {
		t.Fatal("dynamic hazard changed global cost")
	}
}

func TestLootPolicyBoundariesAndStop(t *testing.T) {
	w := ground(70, 3, m("m", 4, 1, 0))
	cfg := game.DefaultConfig()
	d := dispatch{w: w, cfg: cfg}
	q := p{9, 1}
	for _, tc := range []struct {
		name  string
		loot  game.Loot
		limit float64
	}{
		{"coins", game.Loot{Pocket: game.Pocket{Coins: 3}}, 4},
		{"belt", game.Loot{Equipment: game.Equipment{Belt: 1}}, 4},
		{"armor", game.Loot{Equipment: game.Equipment{Armor: 1}}, 4},
		{"cap", game.Loot{Equipment: game.Equipment{Cap: 1}}, 4},
		{"cheese", game.Loot{Pocket: game.Pocket{Cheese: 1}}, 8},
		{"boots", game.Loot{Equipment: game.Equipment{Boots: 1}}, 20},
	} {
		l := tc.loot
		l.LastSeenTurn = w.TurnNo
		w.Loot[q] = l
		if d.lootValue(w.Mice[0], q, tc.limit) <= 0 || d.lootValue(w.Mice[0], q, tc.limit+.1) > 0 {
			t.Fatal(tc.name)
		}
	}
	w.Loot[q] = game.Loot{Pocket: game.Pocket{Cheese: 1}, LastSeenTurn: w.TurnNo}
	w.Mice[0].Pocket.Cheese = 1
	if d.lootValue(w.Mice[0], q, 0) != 0 {
		t.Fatal("healthy mouse already has cheese")
	}
	w.Mice[0].HP = 75
	if d.lootValue(w.Mice[0], q, 8) <= 0 {
		t.Fatal("injured mouse skipped cheese")
	}
	w.Confirmed = []p{w.Estimate.Center}
	w.Loot[q] = game.Loot{Pocket: game.Pocket{Coins: 3}, LastSeenTurn: w.TurnNo}
	closer := p{5, 1}
	w.Loot[closer] = game.Loot{Pocket: game.Pocket{Coins: 1}, LastSeenTurn: w.TurnNo}
	got := plan(t, w, cfg)
	if got.Goals["m"].Target != q || got.Mice[0].Path[4] != q {
		t.Fatal("confirmed value / (detour + 1)", got)
	}
	delete(w.Loot, q)
	delete(w.Loot, closer)
	for _, steps := range []int{25, 26} {
		end := w.Mice[0].Position.Add(p{steps, 0})
		w.Loot[end] = game.Loot{Equipment: game.Equipment{Boots: 1}, LastSeenTurn: w.TurnNo}
		got := plan(t, w, cfg)
		if (got.Goals["m"].Mode == "loot") != (steps == 25) {
			t.Fatal("local radius", steps, got.Goals)
		}
		delete(w.Loot, end)
	}
}

func TestFogUWallReachesCenter(t *testing.T) {
	cfg := game.DefaultConfig()
	target := *cfg.PriorCenter
	mouse := m("scout", 430, 455, 1)
	var tr world.Tracker
	var planner Planner
	var moves []game.MoveResult
	wall := func(q p) bool {
		return q[0] == 438 && q[1] >= 447 && q[1] <= 463 ||
			(q[1] == 447 || q[1] == 463) && q[0] >= 420 && q[0] <= 438
	}
	type state struct {
		pos     p
		version uint64
	}
	seen := map[state]bool{}
	retreated := false
	for turn := 1; turn <= 45; turn++ {
		s := game.Snapshot{RoundID: "U", TurnNo: turn, Mice: []game.Mouse{mouse}, Moves: moves}
		for dx := -4; dx <= 4; dx++ {
			for dy := -4; dy <= 4; dy++ {
				q := mouse.Position.Add(p{dx, dy})
				if wall(q) {
					s.Walls = append(s.Walls, q)
				} else {
					s.Cells = append(s.Cells, q)
				}
			}
		}
		tr.Update(s, time.Unix(int64(turn), 0), time.Time{}, cfg)
		key := state{mouse.Position, tr.World.GridVersion}
		if seen[key] {
			t.Fatal("repeated position with identical topology", key, turn)
		}
		seen[key] = true
		d := planner.Decide(context.Background(), &tr.World, cfg)
		path := d.Mice[0].Path
		if len(path) == 0 || len(path) > mouse.Speed {
			t.Fatal("stalled", turn, d)
		}
		tr.Remember(d.Command)
		result := game.MoveResult{MouseID: mouse.ID, Requested: len(path), Completed: true}
		for _, q := range path {
			if wall(q) {
				result.Completed, result.Reason = false, "wall"
				break
			}
			if mouse.Position.Dist(q) != 1 {
				t.Fatal("non-adjacent", path)
			}
			result.Steps++
			mouse.Position = q
			if q[0] < 420 {
				retreated = true
			}
		}
		end := mouse.Position
		result.Position = &end
		moves = []game.MoveResult{result}
		if end == target {
			if !retreated {
				t.Fatal("crossed a sealed wall")
			}
			return
		}
	}
	t.Fatal("failed to reach the center", mouse.Position)
}

func TestSoftLeaderPenaltyAtFork(t *testing.T) {
	w := ground(100, 100, m("scout", 30, 30, 1))
	w.Estimate.Center = p{60, 60}
	cfg := game.DefaultConfig()
	var n FlatNav
	n.sync(w, cfg)
	n.wave(context.Background(), w)
	d := dispatch{nav: &n, w: w, cfg: cfg, bypass: new(localSearch), ends: map[p]string{}}
	j := job{mouse: w.Mice[0], target: w.Estimate.Center}
	leader := d.gradient(&j, 0)
	d.leader = leader
	pair, third := d.gradient(&j, 1), d.gradient(&j, 2)
	if len(leader) == 0 || !slices.Equal(leader, pair) || third[0] == leader[0] {
		t.Fatal(leader, pair, third)
	}
}

func TestPhaseThreeCombinedDamage(t *testing.T) {
	left := game.EnemyMouse{Mouse: game.Mouse{ID: "left", Position: p{441, 455}, Facing: game.Right, Speed: 7, Pocket: game.Pocket{Cheese: 1}}}
	// The boosted mouse can travel 13 steps before its final strike.
	secondLeft := game.EnemyMouse{Mouse: game.Mouse{ID: "second-left", Position: p{449, 454}, Facing: game.Right, Speed: 5}}
	right := game.EnemyMouse{Mouse: game.Mouse{ID: "right", Position: p{458, 455}, Facing: game.Left, Speed: 5}}
	for _, tc := range []struct {
		name                 string
		hp, cheese, armor    int
		enemies              []game.EnemyMouse
		facing               game.Dir
		wantDamage, wantHeal int
		wantFace             game.Dir
	}{
		{"two side hits", 60, 1, 0, []game.EnemyMouse{left, right}, game.Up, 60, 1, ""},
		{"two rear hits", 80, 0, 0, []game.EnemyMouse{left, secondLeft}, game.Right, 100, 0, game.Left},
		{"fatal frontal twenty", 20, 1, 0, []game.EnemyMouse{left}, game.Left, 20, 1, ""},
		{"no turn survives twenty", 20, 0, 0, []game.EnemyMouse{left}, game.Left, 20, 0, ""},
		{"one armor charge", 60, 1, 1, []game.EnemyMouse{left, right}, game.Up, 30, 0, ""},
		{"armor still leaves two hits", 60, 1, 1, []game.EnemyMouse{left, right, secondLeft}, game.Up, 60, 1, ""},
		{"healing capped at one hundred", 80, 1, 0, []game.EnemyMouse{left, secondLeft}, game.Right, 100, 0, game.Left},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ground(0, 0, m("carrier", 455, 455, 3))
			w.Estimate = game.Estimate{Valid: true, Center: p{460, 455}, Radius: 30}
			mouse := &w.Mice[0]
			mouse.HP, mouse.Pocket.Cheese, mouse.Equipment.Armor, mouse.Facing = tc.hp, tc.cheese, tc.armor, tc.facing
			w.Enemy = tc.enemies
			world.ProjectDashes(w)
			if damage := incoming(w.DashHits[mouse.Position], mouse.Facing, mouse.Equipment.Armor > 0); damage != tc.wantDamage {
				t.Fatalf("incoming damage = %d, want %d", damage, tc.wantDamage)
			}
			act := plan(t, w, game.DefaultConfig()).Mice[0]
			if act.Heal != tc.wantHeal || act.Facing != tc.wantFace || (act.Heal > 0 || act.Facing != "") && len(act.Path) > 0 {
				t.Fatal(act)
			}
		})
	}
	for _, alter := range []func(*game.EnemyMouse){func(e *game.EnemyMouse) { e.Speed = 5 }, func(e *game.EnemyMouse) { e.Pocket.Cheese = 0 }, func(e *game.EnemyMouse) { e.Facing = game.Left }, func(e *game.EnemyMouse) { e.DashCooldown = 1 }} {
		w := ground(0, 0, m("carrier", 455, 455, 3))
		e := left
		alter(&e)
		w.Enemy = []game.EnemyMouse{e}
		world.ProjectDashes(w)
		if w.DashHits[w.Mice[0].Position] != [4]int{} {
			t.Fatal(e)
		}
	}
}

func TestFlatNavResyncAndRoundChange(t *testing.T) {
	w := ground(8, 2, m("m", 1, 1, 0))
	cfg := game.DefaultConfig()
	var n FlatNav
	n.sync(w, cfg)
	if n.width != 1024 {
		t.Fatal(n.width)
	}
	q := p{2, 1}
	w.SetCell(q, game.Cell{Kind: game.Wall})
	n.sync(w, cfg)
	if n.cost[n.index(q)] != 0 || len(w.DirtyCells) != 0 {
		t.Fatal("missed dirty cell")
	}
	version := w.GridVersion
	w.SetCell(q, game.Cell{Kind: game.Wall, LastSeenTurn: 4})
	if version != w.GridVersion || len(w.DirtyCells) != 0 {
		t.Fatal("timestamp revised topology")
	}
	remote := p{1500, 1500}
	w.SetCell(remote, game.Cell{Kind: game.Floor})
	n.sync(w, cfg)
	if n.width != 2048 || n.cost[n.index(remote)] != 10 || n.cost[n.index(q)] != 0 {
		t.Fatal("lost cells when growing")
	}
	w.RoundID = "next"
	w.Grid = game.Grid{q: {Kind: game.Floor}}
	n.sync(w, cfg)
	if n.cost[n.index(q)] != 10 {
		t.Fatal("round reused wall")
	}
	n.gen = ^uint32(0)
	n.wave(context.Background(), w)
	if n.gen != 1 || n.distance(n.index(q)) == unreachable {
		t.Fatal("generation wrap")
	}
}

func BenchmarkPlanFiveMice911(b *testing.B)               { benchmarkFive(b, false) }
func BenchmarkChangingMapFiveMiceEnemies911(b *testing.B) { benchmarkFive(b, true) }

func benchmarkFive(b *testing.B, enemies bool) {
	cfg := game.DefaultConfig()
	w := ground(0, 0, m("south", 529, 891, 1), m("west", 96, 713, 2), m("north", 507, 16, 1), m("east", 894, 508, 1), m("northwest", 160, 126, 2))
	w.Estimate = game.Estimate{Valid: true, Center: *cfg.PriorCenter, Radius: 442}
	// Sparse surveyed corridors and side walls embedded in a 911x911 arena.
	// Most of the interior is still fog, and all five starts are near the rim.
	for y := 0; y < 911; y++ {
		for x := 0; x < 911; x++ {
			q := p{x, y}
			delta := q.Sub(w.Estimate.Center)
			switch {
			case x == 0 || y == 0 || x == 910 || y == 910:
				w.Grid[q] = game.Cell{Kind: game.Wall}
			case delta[0]*delta[0]+delta[1]*delta[1] <= 442*442:
				if y%49 < 2 || x%53 == 0 {
					w.Grid[q] = game.Cell{Kind: game.Floor}
				} else if y%49 == 2 && x%19 < 12 {
					w.Grid[q] = game.Cell{Kind: game.Wall}
				}
			}
		}
	}
	for _, mouse := range w.Mice {
		for dx := -6; dx <= 6; dx++ {
			for dy := -6; dy <= 6; dy++ {
				w.Grid[mouse.Position.Add(p{dx, dy})] = game.Cell{Kind: game.Floor}
			}
		}
		q := mouse.Position.Add(p{2, 0})
		w.Loot[q] = game.Loot{Pocket: game.Pocket{Coins: 1}}
		w.TrapsKnown[mouse.Position.Add(p{1, 2})] = game.Trap{Type: "hatch"}
	}
	if enemies {
		w.Size = &[2]int{911, 911}
		for _, m := range w.Mice {
			w.Enemy = append(w.Enemy, game.EnemyMouse{Mouse: game.Mouse{ID: "enemy-" + m.ID, HP: 100, Speed: 5, Facing: game.Left, Position: m.Position.Add(p{6, 1})}})
		}
	}
	var planner Planner
	planner.nav.sync(w, cfg)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.TurnNo++
		kind := game.Floor
		if i%2 == 0 {
			kind = game.Wall
		}
		if enemies {
			for j := range w.Enemy {
				w.Enemy[j].Facing = game.Directions[(i+j)%4]
			}
		}
		w.SetCell(p{460, 460}, game.Cell{Kind: kind})
		for q, l := range w.Loot {
			l.LastSeenTurn = w.TurnNo
			w.Loot[q] = l
		}
		d := planner.Decide(context.Background(), w, cfg)
		if len(d.Mice) != 5 {
			b.Fatal("incomplete squad")
		}
	}
}

func TestFarCarriersAimAtDifferentReachableExitCells(t *testing.T) {
	w := ground(100, 10, m("first", 0, 4, 5), m("second", 1, 6, 5))
	exit := p{80, 5}
	decoy := p{82, 5}
	w.Confirmed = []p{exit, decoy}
	w.Grid[exit] = game.Cell{Kind: game.ExitConfirmed}
	w.Grid[decoy] = game.Cell{Kind: game.ExitConfirmed}
	for _, dir := range game.Directions {
		w.Grid[decoy.Add(dir.Delta())] = game.Cell{Kind: game.Wall}
	}
	d := plan(t, w, game.DefaultConfig())
	got := map[p]bool{}
	for _, j := range d.Mice {
		target := d.Goals[j.ID].Target
		if got[target] || target == decoy || target.Dist(exit) > 4 || len(j.Path) != 5 {
			t.Fatal(d.Goals, d.Mice)
		}
		got[target] = true
	}
}

func TestWaveSourcesFogBoundaryAndHeadroom(t *testing.T) {
	cfg := game.DefaultConfig()
	w := ground(0, 0, m("m", 490, 455, 1))
	w.Estimate = game.Estimate{Valid: true, Center: p{455, 455}, Radius: 60}
	w.SetCell(p{453, 453}, game.Cell{Kind: game.Spawn, SpawnGroup: 1})
	w.SetCell(p{454, 453}, game.Cell{Kind: game.Wall})
	for x := 458; x <= 530; x++ {
		w.SetCell(p{x, 455}, game.Cell{Kind: game.Floor})
	}
	var n FlatNav
	n.sync(w, cfg)
	n.wave(context.Background(), w)
	base := n.distance(n.index(w.Mice[0].Position))
	if len(n.goals) != 23 || n.distance(n.index(p{515, 455})) != base+250 || n.distance(n.index(p{516, 455})) != unreachable {
		t.Fatal(n.goals, base, n.settledThrough)
	}
	if n.cost[n.index(p{455, 530})] != fogCost || n.cost[n.index(p{455, 531})] != 0 {
		t.Fatal("unknown crossed circular boundary")
	}
}

func BenchmarkLocalBFS25(b *testing.B) {
	w := ground(75, 75, m("m", 35, 35, 1))
	w.BallDangerHard[p{34, 35}] = 1
	w.TrapsKnown[p{33, 33}] = game.Trap{Type: "hatch"}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	var s localSearch
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.build(&n, w.Mice[0], localRadius, false, false)
	}
}

// Independently relax forward edges on a small closed map. This checks the
// Dial offer order when paths cross terrain changes and directed spawn doors.
func TestReverseWaveMatchesForwardCosts(t *testing.T) {
	const width, height = 19, 15
	w := ground(width, height, m("scout", 3, 4, 1), m("runner", 16, 11, 2))
	w.Confirmed = []p{{10, 7}, {12, 8}}
	w.Estimate = game.Estimate{Valid: true, Center: p{11, 7}, Radius: 25}
	for q := range w.Grid {
		cell := game.Cell{Kind: game.Floor}
		switch {
		case q[0] == 0 || q[0] == width-1 || q[1] == 0 || q[1] == height-1:
			cell.Kind = game.Wall
		case slices.Contains(w.Confirmed, q):
			cell.Kind = game.ExitConfirmed
		case q[1] == 4 && q[0] >= 2 && q[0] <= 5:
			cell.Kind, cell.SpawnGroup = game.Spawn, 1
		case q[1] == 5 && q[0] >= 2 && q[0] <= 5:
			cell.Kind, cell.SpawnGroup = game.Spawn, 2
		case (q[0]*13+q[1]*23)%11 == 0:
			cell.Kind = game.Wall
		case (q[0]+q[1])%4 == 0:
			cell.Kind = game.Unknown
		}
		w.Grid[q] = cell
		w.Visits[q] = 1 // Only the two confirmed cells seed the wave.
		if (q[0]+2*q[1])%7 == 0 {
			w.TrapsKnown[q] = game.Trap{Type: "teleport"}
		}
	}
	cost := map[p]int32{}
	for q := range w.Grid {
		cost[q] = unreachable
	}
	for _, q := range w.Confirmed {
		cost[q] = 0
	}
	for changed := true; changed; {
		changed = false
		for q, c := range w.Grid {
			if c.Kind == game.Wall {
				continue
			}
			for _, dir := range game.Directions {
				to := q.Add(dir.Delta())
				if !w.Grid.CanStep(q, to) || cost[to] == unreachable {
					continue
				}
				v := int32(10)
				if w.Grid[to].Kind == game.Unknown {
					v = fogCost
				}
				if _, ok := w.TrapsKnown[to]; ok {
					v += 300
				}
				if next := cost[to] + v; next < cost[q] {
					cost[q] = next
					changed = true
				}
			}
		}
	}
	var n FlatNav
	n.sync(w, game.DefaultConfig())
	n.wave(context.Background(), w)
	limit := max(cost[w.Mice[0].Position], cost[w.Mice[1].Position]) + 250
	for q, want := range cost {
		if want > limit {
			want = unreachable
		}
		if got := n.distance(n.index(q)); got != want {
			t.Fatalf("at %v distance = %d, want %d", q, got, want)
		}
	}
}
