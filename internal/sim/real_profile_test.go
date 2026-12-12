package sim

import (
	"fmt"
	"testing"

	"datsescape/internal/game"
)

// Flood only inside the annulus. A path that detours through the maze
// cannot repair a missing sector. In addition, check both boundary circles.
func checkRealRing(t *testing.T, a *arena, lo, hi int, clean bool) {
	t.Helper()
	inside := func(p point) bool {
		d := sq(p.Sub(a.center))
		return lo*lo <= d && d <= hi*hi
	}
	start := a.center.Add(point{hi, 0})
	seen := map[point]bool{start: true}
	queue := []point{start}
	for j := 0; j < len(queue); j++ {
		for _, dir := range game.Directions {
			q := queue[j].Add(dir.Delta())
			if inside(q) && !seen[q] && a.open(q) && a.spawn(q) == 0 {
				seen[q] = true
				queue = append(queue, q)
			}
		}
	}
	for i, open := range a.floor {
		p := a.pos(i)
		if !inside(p) {
			continue
		}
		if !open || !seen[p] || a.dist[i] < 0 || a.spawn(p) != 0 {
			t.Fatalf("ring [%d,%d] broken at %v", lo, hi, p)
		}
		if clean && a.traps[p].Type != "" {
			t.Fatalf("trap on clean ring %v", p)
		}
	}
	t.Logf("ring [%d,%d] connected floor=%d", lo, hi, len(seen))
}

// Count complete wall-to-wall cross sections (1..4) as in R1/R2.
// Exclude the perimeter doors and the exit from the sample.
func realWidths(a *arena) [5]int {
	var widths [5]int
	for i, open := range a.floor {
		p := a.pos(i)
		if !open || sq(p.Sub(a.center)) >= (a.radius-22)*(a.radius-22) || a.exit(p) {
			continue
		}
		for _, d := range [2]point{{1, 0}, {0, 1}} {
			if a.open(p.Sub(d)) {
				continue
			}
			w := 1
			for q := p.Add(d); w <= 4 && a.open(q); q = q.Add(d) {
				w++
			}
			if w <= 4 {
				widths[w]++
			}
		}
	}
	return widths
}

func TestRealProfileGeometry(t *testing.T) {
	for _, tc := range []struct{ size, teams, seed int }{{823, 200, 42}, {823, 345, 43}, {911, 345, 44}} {
		t.Run(fmt.Sprintf("%d-%d-%d", tc.size, tc.teams, tc.seed), func(t *testing.T) {
			a, err := generateProfile(tc.size, tc.teams, int64(tc.seed), realDensities, nil, ProfileFinalsReal)
			if err != nil {
				t.Fatal(err)
			}
			if !a.seven || !a.finals || !a.live || !a.hard || a.real == nil || len(a.rooms) < tc.teams {
				t.Fatal("wrong map type or capacity")
			}
			checkRealRing(t, a, a.radius-20, a.radius-15, true)
			inner := (a.radius - 9) / 2
			checkRealRing(t, a, inner-5, inner, false)
			for i, r := range a.rooms {
				if len(r.hardCells) != 9 || a.dist[a.index(r.door)] < 0 {
					t.Fatalf("bad room %d", i)
				}
				doors := 0
				for _, p := range r.hardCells {
					if a.spawn(p) != int32(i+1) || a.dist[a.index(p)] < 0 {
						t.Fatalf("overlap/disconnected at %v", p)
					}
					for _, d := range game.Directions {
						q := p.Add(d.Delta())
						if a.open(q) && a.spawn(q) != int32(i+1) {
							if q != r.door {
								t.Fatalf("hole %v in room %d", q, i)
							}
							doors++
						}
					}
				}
				if doors != 1 {
					t.Fatalf("room %d has %d doors", i, doors)
				}
			}
			var hatches, teleports int
			for p, v := range a.traps {
				if !a.open(p) || a.spawn(p) != 0 || a.exit(p) {
					t.Fatal("illegal trap", p)
				}
				switch v.Type {
				case "hatch":
					hatches++
				case "teleport":
					teleports++
				default:
					t.Fatal(v)
				}
			}
			if hatches == 0 || teleports == 0 || len(a.balls) == 0 {
				t.Fatal("empty hazard population")
			}
			// Check both halves of every trajectory all the way to the
			// reflecting walls, including cells a ball crosses between ticks.
			for _, b := range a.balls {
				d := b.facing.Delta()
				for _, v := range [2]point{d, point{}.Sub(d)} {
					for p := b.pos; a.open(p); p = p.Add(v) {
						if sq(p.Sub(a.center)) >= (a.radius-20)*(a.radius-20) || a.traps[p].Type != "" || a.exit(p) || a.spawn(p) != 0 {
							t.Fatalf("unsafe ball lane from %v at %v", b, p)
						}
					}
				}
			}
			w := realWidths(a)
			ratio := float64(w[2]) / float64(w[1]+w[2]+w[3]+w[4])
			t.Logf("rooms=%d hatch=%d teleport=%d balls=%d W1..4=%v W2=%.3f%%", len(a.rooms), hatches, teleports, len(a.balls), w[1:], 100*ratio)
			if w[1] != 0 || ratio < .815 || ratio > .86 {
				t.Fatal("corridor widths outside finals distribution")
			}
		})
	}
}

func TestRealSmallBoardConnectivity(t *testing.T) {
	for _, size := range []int{51, 101, 119, 151} {
		a, err := generateProfile(size, 5, 1, realDensities, nil, ProfileFinalsReal)
		if err != nil {
			t.Fatal(err)
		}
		checkRealRing(t, a, a.radius-20, a.radius-15, true)
		for i, open := range a.floor {
			if open && a.dist[i] < 0 {
				t.Fatalf("%d: unreachable floor at %v", size, a.pos(i))
			}
		}
	}
}

func TestRealProfileLobby(t *testing.T) {
	o := ProfileDefaults(ProfileFinalsReal)
	if o.Diameter != 823 || o.Teams != 200 || o.Turns != 900 || o.Workers != 2 || o.Rounds != 1 ||
		o.Rules.BaseSpeed != 8 || o.Rules.BaseDash != 11 || o.Rules.SpawnImmunity != 7 || o.Rules.BallDisarmTurns != 0 {
		t.Fatal(o)
	}
	for _, n := range []int{70, 200, 345, 346} {
		o.Teams = n
		if (o.validate(1) == nil) != (n <= 345) {
			t.Fatalf("bad capacity %d", n)
		}
	}
	o.Teams = 345
	e, err := NewEngine(o, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		unique := map[string]bool{}
		if len(e.occ) != 345*7 || len(e.ids) != len(e.occ) {
			t.Fatal("missing mice", len(e.occ))
		}
		for ti, team := range e.teams {
			if unique[team.Name] || team.Triggers == nil || team.Invalid != 0 {
				t.Fatal(ti, team.Name)
			}
			unique[team.Name] = true
			for k, u := range e.roster(ti) {
				i, ok := e.occ[u.Position]
				if !u.live || u.Speed != 8 || !ok || i != ti*7+k || e.board.spawn(u.Position) == 0 {
					t.Fatal(ti, k, u)
				}
			}
		}
	}
	check()
	for range 25 {
		e.Step(nil)
	}
	check()
	o.Teams, o.Diameter, o.FinalsMirrors = 8, 151, 2
	m, err := newMatch(o, []game.Config{game.DefaultConfig(), game.DefaultConfig()}, nil, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.real) != 4 || len(m.finals) != 0 || len(m.rivals) != 0 || len(m.mirrors) != 2 {
		t.Fatal("wrong allocation")
	}
	for i, name := range []string{"our-0", "our-1", "mirror-0", "mirror-1", "ring_wolfpack-0", "hybrid_relay-0", "explorer-0", "mid_camper-0"} {
		if m.engine.teams[i].Name != name {
			t.Fatal(i, name, m.engine.teams[i].Name)
		}
	}
}

func TestRealNoHazardsOrCutsFromOverlay(t *testing.T) {
	// The overlay must not silently violate either annulus or let an
	// apparently off-track ball roll into it on a later substep.
	for _, kind := range []string{"hatch", "teleport", "wall", "inner wall", "ball", "crossing", "zero direction"} {
		o := &Overlay{cells: map[point]observed{}, traps: map[point]string{}}
		p := point{75, 75 + 58}
		switch kind {
		case "wall":
			o.set(p, observed{})
		case "inner wall":
			o.set(point{75, 75 + 31}, observed{})
		case "hatch", "teleport":
			o.trap(p, kind)
		case "crossing":
			for y := 75 + 46; y <= 75+55; y++ {
				o.set(point{75, y}, observed{open: true})
			}
			o.ballFrames = [][]game.VisibleTrap{{{Position: point{75, 75 + 46}, Facing: game.Up, Active: true, Type: "ball"}}}
		case "ball":
			o.ballFrames = [][]game.VisibleTrap{{{Position: p, Facing: game.Left, Active: true, Type: "ball"}}}
		case "zero direction":
			o.ballFrames = [][]game.VisibleTrap{{{Position: point{75, 75}, Type: "ball"}}}
		}
		if _, err := generateProfile(151, 5, 42, Densities{}, o, ProfileFinalsReal); err == nil {
			t.Fatal("accepted impossible overlay:", kind)
		}
	}
}

func realFixture(kind int) (*Engine, *realRival, *realField) {
	a := newArena(151)
	a.finals, a.hard, a.live, a.seven, a.real = true, true, true, true, new(realMap)
	for y := range a.size {
		for x := range a.size {
			a.carve(point{x, y})
		}
	}
	e := newEngine(a, 42, 900, []string{"our-0", "rival", "other"}, 1, ProfileDefaults(ProfileFinalsReal).Rules)
	r := new(realRival)
	r.init(kind, 0, a.size)
	return e, r, new(realField)
}
func realUnit(e *Engine, ti, slot int, p point, dir game.Dir) *unit {
	i := 7*ti + slot
	u := &e.units[i]
	*u = unit{Mouse: game.Mouse{ID: fmt.Sprintf("u%d", i), HP: 100, Position: p, Facing: dir, Speed: 8}, team: ti, live: true}
	e.ids[u.ID] = i
	e.occ[p] = i
	e.teams[ti].start = 1
	return u
}
func realAction(e *Engine, r *realRival, f *realField) game.Command {
	f.indexWorld(e)
	f.observe(e, 1, r)
	return r.decide(&f.realView)
}

func TestRealWolfpackTargetsEveryTeam(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		ti, x                    int
		protected, boost, attack bool
	}{
		{"our_empty", 0, 80, false, false, true}, {"other_empty", 2, 80, false, false, true},
		{"boost", 2, 87, false, true, true}, {"out_of_range", 2, 87, false, false, false},
		{"immune", 2, 80, true, false, false}, {"behind", 2, 68, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, r, f := realFixture(ringWolfpack)
			u := realUnit(e, 1, 0, point{73, 132}, game.Right)
			target := realUnit(e, tc.ti, 0, point{tc.x, 132}, game.Right)
			target.HP = 50
			u.ImmunityTurns = 3
			if tc.protected {
				target.ImmunityTurns = 1
			}
			if tc.boost {
				u.Pocket.Cheese = 1
			}
			cmd := realAction(e, r, f)
			a := cmd.Mice[0]
			if (a.Target == target.ID) != tc.attack || a.Boost != tc.boost {
				t.Fatalf("unexpected action %+v", a)
			}
			for _, p := range a.Path {
				if !r.onTrack(p) {
					t.Fatal("wolf went off ring", p)
				}
			}
			e.Step([]game.Command{{}, cmd})
			if e.teams[1].Invalid != 0 || (e.teams[1].Kills == 1) != tc.attack || tc.attack && (u.ImmunityTurns != 0 || u.Pocket.Cheese != 0) {
				t.Fatalf("bad resolution %+v %+v", e.teams[1].Stats, u)
			}
		})
	}
	e, r, f := realFixture(ringWolfpack)
	realUnit(e, 1, 0, point{69, 132}, game.Right)
	realUnit(e, 1, 1, point{75, 130}, game.Down)
	realUnit(e, 1, 2, point{75, 134}, game.Up)
	target := realUnit(e, 2, 0, point{75, 132}, game.Right)
	cmd := realAction(e, r, f)
	ends := map[point]bool{}
	for _, a := range cmd.Mice {
		if a.Target != target.ID {
			t.Fatal("pack missed a focus hit", a)
		}
		p := a.Path[len(a.Path)-2]
		if ends[p] {
			t.Fatal("conflicting landings")
		}
		ends[p] = true
	}
	e.Step([]game.Command{{}, cmd})
	if target.live || e.teams[1].Kills != 1 || e.teams[1].Invalid != 0 {
		t.Fatal("focus failed", cmd, e.teams[1].Stats)
	}
}

func TestRealRoles(t *testing.T) {
	e, r, f := realFixture(hybridRelay)
	u := realUnit(e, 1, 0, point{73, 132}, game.Right)
	realUnit(e, 2, 0, point{80, 132}, game.Right)
	u.Pocket.Coins = 2
	if a := realAction(e, r, f).Mice[0]; a.Target != "" {
		t.Fatal("loaded courier attacked", a)
	}
	u.Pocket.Coins = 0
	if a := realAction(e, r, f).Mice[0]; a.Target == "" {
		t.Fatal("hybrid missed attack", a)
	}
	r.deep = point{75, 105}
	for y := 105; y <= 132; y++ {
		r.remember(point{75, y}, realFloor)
	}
	r.startRelay()
	if !r.returning[0] || !r.returning[2] || r.returning[3] || !r.onTrack(r.gate) {
		t.Fatal(r.gate, r.returning)
	}
	u.Position = point{75, 131}
	u.Facing = game.Up
	f.enemy = nil
	f.mice[0] = u.Mouse
	a := r.decide(&f.realView).Mice[0]
	if len(a.Path) == 0 || a.Path[len(a.Path)-1] != (point{75, 123}) {
		t.Fatal("did not follow relay", a)
	}

	e, r, f = realFixture(explorer)
	realUnit(e, 1, 0, point{75, 115}, game.Up)
	e.board.loose[point{75, 109}] = game.Inventory{Pocket: game.Pocket{Coins: 1}}
	if a := realAction(e, r, f).Mice[0]; len(a.Path) != 6 || a.Path[5] != (point{75, 109}) {
		t.Fatal("did not collect coin", a)
	}
	e, r, f = realFixture(realCamper)
	realUnit(e, 1, 0, point{75, 106}, game.Down)
	if a := realAction(e, r, f).Mice[0]; a.Facing != game.Down || len(a.Path) > 0 {
		t.Fatal("camper abandoned post", a)
	}
	realUnit(e, 2, 0, point{75, 111}, game.Up)
	if a := realAction(e, r, f).Mice[0]; a.Target == "" {
		t.Fatal("camper missed enemy", a)
	}
}

// Compare the indexed personal sight masks to the engine's full independent
// snapshots while multiple parties move through doors and into each other.
func TestRealSightAndMovement(t *testing.T) {
	o := ProfileDefaults(ProfileFinalsReal)
	o.Diameter, o.Teams = 251, 70
	m, err := newMatch(o, []game.Config{game.DefaultConfig()}, nil, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := m.engine
	var contacts, dashes int
	for turn := 1; turn <= 24; turn++ {
		m.field.indexWorld(e)
		for i := range m.real {
			ti := 1 + i
			r := &m.real[i]
			m.field.observe(e, ti, r)
			if i%11 == 0 {
				for slot, u := range e.roster(ti) {
					if !u.live {
						continue
					}
					want := map[point]bool{}
					for _, p := range e.vision(u.Mouse) {
						d := p.Sub(u.Position)
						if max(absHard(d[0]), absHard(d[1])) <= realSight {
							want[p] = true
						}
					}
					for _, p := range m.field.touched {
						if m.field.tile(p).seenBy&(1<<slot) == 0 {
							continue
						}
						if !want[p] {
							t.Fatalf("turn %d team %d slot %d saw hidden cell %v", turn, ti, slot, p)
						}
						delete(want, p)
					}
					if len(want) > 0 {
						t.Fatalf("missing visible cells: %v", want)
					}
				}
			}
			contacts += len(m.field.enemy)
			cmd := r.decide(&m.field.realView)
			m.commands[ti] = cmd
			for _, a := range cmd.Mice {
				if a.Target != "" {
					dashes++
				}
				if r.kind != ringWolfpack {
					continue
				}
				u := &e.units[e.ids[a.ID]]
				entered := r.onTrack(u.Position)
				for j, p := range a.Path {
					if j == len(a.Path)-1 && a.Target != "" {
						break
					}
					if entered && !r.onTrack(p) {
						t.Fatalf("wolf cut track from %v via %v", u.Position, p)
					}
					entered = entered || r.onTrack(p)
				}
			}
		}
		e.Step(m.commands)
	}
	var lost int
	for _, team := range e.teams[1:] {
		lost += team.Losses.Spawn
		if team.Invalid != 0 {
			t.Fatalf("rejected actions: %+v", team.Stats)
		}
	}
	t.Logf("contacts=%d dashes=%d spawn losses=%d", contacts, dashes, lost)
	if contacts == 0 || dashes == 0 || lost > 0 {
		t.Fatal("failed encounter or spawn check")
	}
}

func TestRealTriggersIncludeNonlethalContacts(t *testing.T) {
	e, _, _ := realFixture(explorer)
	for ti, p := range []point{{40, 40}, {55, 40}, {70, 40}} {
		u := realUnit(e, ti, 0, p, game.Up)
		u.Equipment.Cap = 1
		switch ti {
		case 0:
			e.board.traps[p] = game.Trap{Type: "hatch"}
		case 1:
			e.board.traps[p] = game.Trap{Type: "teleport"}
		case 2:
			e.board.balls = append(e.board.balls, ball{pos: p, facing: game.Up})
		}
	}
	e.Step(nil)
	var sum Stats
	for i, team := range e.teams {
		if team.lost() != 0 || e.roster(i)[0].HP != 100 {
			t.Fatal(i, team.Stats)
		}
		sum.add(team.Stats)
	}
	if *sum.Triggers != (TrapTriggers{Hatch: 1, Teleport: 1, Ball: 1}) {
		t.Fatal(*sum.Triggers)
	}
}

func TestRealLootRestock(t *testing.T) {
	o := ProfileDefaults(ProfileFinalsReal)
	o.Teams, o.Diameter, o.Densities = 5, 151, Densities{}
	e, err := NewEngine(o, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.board.traps)+len(e.board.balls)+len(e.board.loose)+len(e.board.bags) != 0 {
		t.Fatal("density overrides ignored")
	}
	e.pending = [3]int{70, 80, 90}
	for range 12 {
		e.restock()
	}
	got := [3]int{0, 0, len(e.board.bags)}
	for p, loot := range e.board.loose {
		if !e.board.open(p) || e.board.spawn(p) != 0 || e.board.exit(p) {
			t.Fatal("forbidden loot site", p)
		}
		got[0] += loot.Coins
		got[1] += loot.Cheese
	}
	if got != [3]int{70, 80, 90} || e.pending != [3]int{} {
		t.Fatal(got, e.pending)
	}
}

// Hold the same world fixed for each iteration to measure local decisions,
// excluding the production planner, map generation and round bookkeeping.
func BenchmarkRealRivals(b *testing.B) {
	for _, teams := range []int{70, 200, 345} {
		b.Run(fmt.Sprint(teams), func(b *testing.B) {
			o := ProfileDefaults(ProfileFinalsReal)
			o.Teams = teams
			m, err := newMatch(o, []game.Config{game.DefaultConfig()}, nil, -1, nil)
			if err != nil {
				b.Fatal(err)
			}
			round := func() {
				m.field.indexWorld(m.engine)
				for i := range m.real {
					r := &m.real[i]
					m.field.observe(m.engine, i+1, r)
					m.commands[i+1] = r.decide(&m.field.realView)
				}
			}
			for range 8 {
				round()
				m.engine.Step(m.commands)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				round()
			}
		})
	}
}

// Differential oracle for simultaneous ties, new shorter bids and
// cascades. The original resolver rescans the entire roster each pass.
func TestRealResolveMatchesLegacy(t *testing.T) {
	e := field(10)
	rng := stream(42, 31)
	for trial := range 300 {
		plans := make([]intent, len(e.units))
		for i := range e.units {
			p := point{25 + i%10, 25 + i/10}
			e.units[i] = unit{live: rng.IntN(10) != 0, Mouse: game.Mouse{Position: p}}
			for range rng.IntN(17) {
				p = p.Add(game.Directions[rng.IntN(4)].Delta())
				plans[i].path = append(plans[i].path, p)
			}
		}
		base := append([]intent(nil), plans...)
		e.resolve(base)
		e.resolveReal(plans)
		for i := range plans {
			if len(base[i].path) != len(plans[i].path) || base[i].reason != plans[i].reason {
				t.Fatalf("trial=%d slot=%d got=%v want=%v", trial, i, plans[i].path, base[i].path)
			}
		}
	}
	// A single stationary mouse propagates a one-tile rollback through
	// the entire lobby. Every moving mouse has exactly one losing bid.
	e.units = make([]unit, 345*7)
	plans := make([]intent, len(e.units))
	for i := range e.units {
		e.units[i] = unit{live: true, Mouse: game.Mouse{Position: point{i, 0}}}
		if i > 0 {
			plans[i].path = []point{{i - 1, 0}}
		}
	}
	e.resolveReal(plans)
	for i, p := range plans {
		if len(p.path) != 0 || (i != 0 && p.reason != "collision") {
			t.Fatal(i, p)
		}
	}
}

func TestRealTrackLookAndPersonalSight(t *testing.T) {
	e, r, f := realFixture(ringWolfpack)
	scout := realUnit(e, 1, 0, point{73, 132}, game.Left)
	spotter := realUnit(e, 1, 1, point{74, 133}, game.Right)
	spotter.DashCooldown = 2
	target := realUnit(e, 2, 0, point{79, 132}, game.Right)
	cmd := realAction(e, r, f)
	if len(f.enemy) != 1 || f.enemy[0].seenBy != 2 {
		t.Fatal("wrong witness mask", f.enemy)
	}
	for _, a := range cmd.Mice {
		if a.Target != "" {
			t.Fatalf("unseen or cooling-down strike on %s", target.ID)
		}
	}
	if cmd.Mice[0].Facing != game.Right {
		t.Fatal("did not orient towards shared sighting", cmd)
	}
	// Keep the spotter still so the second observation isolates the
	// scout's change of facing, without a new intervening occupant.
	cmd.Mice = cmd.Mice[:1]
	e.Step([]game.Command{{}, cmd})
	cmd = realAction(e, r, f)
	if cmd.Mice[0].ID != scout.ID || cmd.Mice[0].Target != target.ID {
		t.Fatal("did not follow up after gaining sight", cmd)
	}
}

func TestRealSightResetAndBallCrossing(t *testing.T) {
	e, r, f := realFixture(explorer)
	realUnit(e, 1, 0, point{60, 80}, game.Up)
	realUnit(e, 2, 0, point{60, 92}, game.Down)
	p := point{60, 76}
	e.board.balls = []ball{{pos: p, facing: game.Up}, {pos: p, facing: game.Right}}
	f.indexWorld(e)
	f.observe(e, 1, r)
	if len(f.balls) != 2 || f.tile(p.Add(point{0, -1})).flags&hazard == 0 || f.tile(p.Add(point{1, 0})).flags&hazard == 0 {
		t.Fatal("dropped crossing lane", f.balls)
	}
	hidden := point{110, 110}
	f.reserve(hidden)
	next := new(realRival)
	next.init(explorer, 1, e.board.size)
	f.observe(e, 2, next)
	if len(f.balls) != 0 || f.tile(p).flags != 0 || f.tile(hidden).flags != 0 || next.at(p) != realUnknown {
		t.Fatal("another team's observations leaked")
	}
}
