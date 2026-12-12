package strategy

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

// 180 physical steps from the outer corridor to an inward opening.
// The side walls close every alternative frontier on the way there.
func relayFixture() (*game.World, game.Config) {
	w := ground(0, 0)
	w.Size = &[2]int{823, 823}
	w.Estimate = game.Estimate{Valid: true, Method: "arena size", Center: p{411, 411}, Radius: 411}
	w.RoundEndAt = w.ObservedAt.Add(700 * time.Second)
	w.MouseSpawn = make(map[string]game.SpawnState)
	for x := 18; x <= 201; x++ {
		for y := 410; y <= 412; y++ {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
		}
		for _, y := range []int{409, 413} {
			w.SetCell(p{x, y}, game.Cell{Kind: game.Wall})
		}
	}
	for i := 0; i < 7; i++ {
		a := m(fmt.Sprint(i), 18+i%3, 410+i/3, 0)
		a.Speed = 8
		w.Mice = append(w.Mice, a)
		w.MouseSpawn[a.ID] = game.SpawnOutside
	}
	c := game.DefaultConfig()
	c.CombatMode = game.CombatHybrid
	c.EnableRelay = true
	c.EnableMacroNav = false
	return w, c
}

func relayDecision(t *testing.T, pl *Planner, w *game.World, c game.Config) game.TickDecision {
	t.Helper()
	d := pl.Decide(context.Background(), w, c)
	if _, notes := rules.ValidateAndSanitize(w, d); len(notes) > 0 {
		t.Fatal("unsafe command", notes, d.Goals)
	}
	return d
}
func relayIDs(d game.TickDecision) []string {
	var ids []string
	for id, g := range d.Goals {
		if g.Mode == "relay" || g.Mode == "ring sprint" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestV18RelaySelectionSafetyAndResets(t *testing.T) {
	w, c := relayFixture()
	off := c
	off.EnableRelay = false
	off.EnableRingRelay = true
	if ids := relayIDs(relayDecision(t, new(Planner), w, off)); len(ids) != 0 {
		t.Fatal("B2 requires B1", ids)
	}
	var pl Planner
	d := relayDecision(t, &pl, w, c)
	ids := relayIDs(d)
	if len(ids) != 3 || pl.RelayStats().Direct != 3 {
		t.Fatal(ids, d.Goals, pl.RelayStats())
	}
	slices.Reverse(w.Mice)
	other := relayDecision(t, new(Planner), w, c)
	if !reflect.DeepEqual(d.Goals, other.Goals) {
		t.Fatal("wire order", d.Goals, other.Goals)
	}
	w.LastAccepted = d.Command
	w.TurnNo++
	for i := range w.Mice {
		a := &w.Mice[i]
		if !slices.Contains(ids, a.ID) {
			continue
		}
		for _, cmd := range d.Mice {
			if cmd.ID == a.ID {
				a.Position = cmd.Landing(a.Position)
			}
		}
		a.Pocket.Coins = 5
	}
	d = relayDecision(t, &pl, w, c)
	if !slices.Equal(ids, relayIDs(d)) {
		t.Fatal("lost role on pickup", d.Goals)
	}
	w.TurnNo++
	w.LastAccepted = d.Command
	for i := range w.Mice {
		if w.Mice[i].ID == ids[0] {
			w.Mice[i].HP = 25
			w.Mice[i].Pocket.Cheese = 2
		}
	}
	if d = relayDecision(t, &pl, w, c); d.Goals[ids[0]].Mode != "heal" || !pl.routes[ids[0]].relay.active {
		t.Fatal("heal interrupted", d.Goals)
	}
	w.Confirmed = []p{{411, 411}}
	w.TurnNo++
	if d = relayDecision(t, &pl, w, c); len(relayIDs(d)) > 0 || pl.routes[ids[1]].relay.active {
		t.Fatal("exit", d.Goals)
	}
	w.Confirmed = nil
	w.Expedition.Number++
	w.TurnNo++
	for i := range w.Mice {
		w.Mice[i].Pocket.Coins = 5
	}
	if d = relayDecision(t, &pl, w, c); len(relayIDs(d)) != 0 {
		t.Fatal("new trip loaded", d.Goals)
	}
}

func TestV18RelayExcludesCooldownHazardsAndClosedFront(t *testing.T) {
	for _, kind := range []string{"teleport", "hatch", "caution", "spawn", "closed", "too late", "small squad", "unknown spawn", "unhealthy"} {
		t.Run(kind, func(t *testing.T) {
			w, c := relayFixture()
			switch kind {
			case "closed":
				for y := 408; y <= 414; y++ {
					for x := 202; x < 206; x++ {
						if y <= 409 || y >= 413 || x == 205 {
							w.SetCell(p{x, y}, game.Cell{Kind: game.Wall})
						}
					}
				}
			case "too late":
				w.RoundEndAt = w.ObservedAt.Add(52 * time.Second)
			case "small squad":
				w.Mice = w.Mice[:3]
			case "unknown spawn":
				w.MouseSpawn = nil
			case "unhealthy":
				for i := 1; i < len(w.Mice); i++ {
					w.Mice[i].HP = 74
				}
			default:
				w.TempTrapCaution = make(map[p]int)
				for y := 410; y <= 412; y++ {
					q := p{80, y}
					switch kind {
					case "caution":
						w.TempTrapCaution[q] = w.TurnNo - 1
					case "spawn":
						w.SetCell(q, game.Cell{Kind: game.Spawn})
					default:
						w.TrapsKnown[q] = game.Trap{Type: kind, ActiveAgainTurn: 1000}
					}
				}
			}
			on := relayDecision(t, new(Planner), w, c)
			c.EnableRelay = false
			if off := relayDecision(t, new(Planner), w, c); !reflect.DeepEqual(on, off) {
				t.Fatal(on.Goals, off.Goals)
			}
		})
	}
}

func TestV18LiveKnownRelay(t *testing.T) {
	for _, tc := range []struct {
		id     string
		turn   int
		active bool
	}{
		{"18560", 256, false}, {"18561", 607, true}, {"18562", 272, true}, {"18565", 577, false}, {"18566", 779, true}, {"18569", 290, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			v18Prefix(t, tc.id, tc.turn, func(w *game.World, c game.Config) {
				if w.TurnNo != tc.turn {
					return
				}
				c.EnableRelay = true
				var pl Planner
				d := relayDecision(t, &pl, w, c)
				ids := relayIDs(d)
				if (len(ids) > 0) != tc.active || len(ids) > 3 {
					t.Fatal("unexpected assignment", d.Goals, pl.relay.goal)
				}
				if tc.active {
					best := math.MaxInt
					for _, m := range w.Mice {
						if k := pl.relay.field.steps(pl.nav.index(m.Position)); k >= 0 {
							best = min(best, k)
						}
					}
					r := radial(pl.relay.goal, pl.nav.center)
					t.Logf("front %v r %.2f, steps %d, assigned %v", pl.relay.goal, r, best, ids)
					if r >= 240 || best > 320 && r > 215 || best > 420 {
						t.Fatal("travel limit")
					}
				}
			})
		})
	}
}

func TestV18R4T393RingConnectivity(t *testing.T) {
	v18Prefix(t, "18572", 393, func(w *game.World, c game.Config) {
		if w.TurnNo != 393 {
			return
		}
		c.EnableRelay, c.EnableRingRelay = true, true
		var pl Planner
		if d := relayDecision(t, &pl, w, c); len(relayIDs(d)) != 0 {
			t.Fatal("assigned a lone mouse")
		}
		n := &pl.nav
		var starts []int32
		for q, v := range w.Grid {
			r := radial(q, n.center)
			if r >= 391 && r <= 396 && v.Kind == game.Floor {
				starts = append(starts, int32(n.index(q)))
			}
		}
		var f relayField
		f.flood(n, starts, 480)
		low := math.Inf(1)
		var deepest p
		for _, i := range f.queue {
			q := n.point(int(i))
			if r := radial(q, n.center); r < low {
				low, deepest = r, q
			}
		}
		if math.Abs(low-203.12) > .005 || deepest != (p{418, 614}) || f.steps(n.index(p{392, 531})) >= 0 {
			t.Fatal("joined teleport islands", deepest, low)
		}
		// The lowest floor has two walls. Require a real inward frontier
		// in its connected component, not an order to probe a known wall.
		if _, ok := n.relayFront(n.index(deepest)); ok {
			t.Fatal("not a frontier")
		}
		for _, tc := range []struct {
			q    p
			want bool
		}{{deepest, true}, {p{392, 531}, false}} {
			f.flood(n, []int32{int32(n.index(tc.q))}, 480)
			if (len(f.entries(n)) > 0) != tc.want {
				t.Fatal("false reverse reachability", tc.q)
			}
		}
		t.Logf("known floor %.2f at %v, island %.2f rejected", low, deepest, radial(p{392, 531}, n.center))
	})
}

func ringFixture(arc int) (*game.World, game.Config) {
	w, c := relayFixture()
	c.EnableRingRelay = true
	theta := float64(arc) / 393
	x, y := 411-int(math.Round(393*math.Cos(theta))), 411+int(math.Round(393*math.Sin(theta)))
	for i := range w.Mice {
		w.Mice[i].Position = p{x + i%3, y + i/3}
	}
	for dx := -12; dx <= 12; dx++ {
		for dy := -12; dy <= 12; dy++ {
			q := p{x + dx, y + dy}
			kind := game.Floor
			if dy == -4 && dx >= -3 && dx <= 3 {
				kind = game.Wall
			}
			w.SetCell(q, game.Cell{Kind: kind})
		}
	}
	return w, c
}
func TestV18RingSprintArcAndSwitch(t *testing.T) {
	for _, tc := range []struct{ arc, limit, remaining, count int }{
		{90, 320, 65, 3}, {90, 320, 62, 0}, {430, 320, 200, 0}, {430, 650, 200, 3}, {700, 650, 500, 0},
	} {
		w, c := ringFixture(tc.arc)
		c.RelayRingArc = tc.limit
		w.RoundEndAt = w.ObservedAt.Add(time.Duration(tc.remaining) * time.Second)
		var pl Planner
		d := relayDecision(t, &pl, w, c)
		ids := relayIDs(d)
		if len(ids) != tc.count || pl.RelayStats().Ring != tc.count {
			t.Fatalf("%+v %v stats=%v entry=%v", tc, d.Goals, pl.RelayStats(), pl.relay.entry)
		}
		if tc.count == 0 {
			continue
		}
		for i, m := range w.Mice {
			if !slices.Contains(ids, m.ID) {
				continue
			}
			a := d.Mice[i]
			if d.Goals[m.ID].Mode != "ring sprint" || len(a.Path) == 0 {
				t.Fatal(a)
			}
			for _, q := range a.Path {
				if w.Grid[q].Kind == game.Wall || relayObstacle(w, q) {
					t.Fatal("crossed wall", a)
				}
			}
			end := a.Landing(m.Position)
			if pl.nav.ringArc(end, pl.relay.entry) >= pl.nav.ringArc(m.Position, pl.relay.entry) {
				t.Fatal("no angular gain", m.Position, end)
			}
		}
		if tc.arc != 90 {
			continue
		}
		w.LastAccepted = d.Command
		w.TurnNo++
		// A newly revealed link proves connectivity even before reaching the entry.
		for y := 410; y <= w.Mice[0].Position[1]; y++ {
			w.SetCell(p{27, y}, game.Cell{Kind: game.Floor})
		}
		d = relayDecision(t, &pl, w, c)
		if pl.RelayStats().Transfers != 3 {
			t.Fatal("failed phase change", pl.RelayStats(), d.Goals)
		}
		for _, id := range ids {
			if d.Goals[id].Mode != "relay" {
				t.Fatal(d.Goals)
			}
		}
		w.LastAccepted = d.Command
		w.TurnNo++
		w.SetCell(p{27, 430}, game.Cell{Kind: game.Wall})
		if len(relayIDs(relayDecision(t, &pl, w, c))) != 0 {
			t.Fatal("tracked through broken shaft")
		}
	}
}

func TestV18RelayProgressAndCooldown(t *testing.T) {
	for _, ring := range []bool{false, true} {
		w, c := relayFixture()
		limit := 3
		if ring {
			w, c = ringFixture(90)
			limit = 6
		}
		var pl Planner
		d := relayDecision(t, &pl, w, c)
		ids := relayIDs(d)
		for i := 1; i <= limit; i++ {
			w.TurnNo++
			w.LastAccepted = d.Command
			d = relayDecision(t, &pl, w, c)
			for _, id := range ids {
				r := pl.routes[id].relay
				if r.active != (i < limit) || i == limit && r.until != w.TurnNo+15 {
					t.Fatalf("ring=%v i=%d id=%s state=%+v", ring, i, id, r)
				}
			}
		}
	}
	// Heal and missing commands cannot consume the three walk attempts.
	w, c := relayFixture()
	var pl Planner
	d := relayDecision(t, &pl, w, c)
	id := relayIDs(d)[0]
	for i := 1; i <= 8; i++ {
		w.TurnNo++
		w.LastAccepted = game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo - 1, Mice: []game.MouseAction{{ID: id, Heal: 1}}}
		if i == 3 {
			w.TurnNo++
		}
		d = relayDecision(t, &pl, w, c)
		if !pl.routes[id].relay.active {
			t.Fatal("defence or gap counted as attempted move", i, d.Goals)
		}
	}
	w.LastAccepted = game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{{ID: id, Heal: 1}}}
	w.TurnNo++
	if relayDecision(t, &pl, w, c); pl.routes[id].relay.active {
		t.Fatal("eight idle turns")
	}
}

func TestV18LongRelayAndProbe(t *testing.T) {
	w, c := relayFixture()
	var pl Planner
	d := relayDecision(t, &pl, w, c)
	ids := relayIDs(d)
	if len(ids) != 3 {
		t.Fatal(ids)
	}
	// Follow one runner on actual accepted commands, beyond the 8-turn cache TTL.
	id := ids[0]
	w.Mice = slices.DeleteFunc(w.Mice, func(m game.Mouse) bool { return m.ID != id })
	for i := 1; i <= 30; i++ {
		for _, a := range d.Mice {
			if a.ID == id {
				w.Mice[0].Position = a.Landing(w.Mice[0].Position)
			}
		}
		w.LastAccepted = d.Command
		w.TurnNo++
		d = relayDecision(t, &pl, w, c)
		if d.Goals[id].Mode == "probe frontier" {
			if i < 20 || len(d.Mice[0].Path) != 1 || w.Grid[d.Mice[0].Path[0]].Kind != game.Unknown || pl.RelayStats().Arrivals != 1 || pl.RelayStats().Probes != 1 {
				t.Fatal(i, d, pl.RelayStats())
			}
			return
		}
		if d.Goals[id].Mode != "relay" {
			t.Fatal("premature release", i, d.Goals)
		}
	}
	t.Fatal("no probe")
}

func TestV18RelayPhysicalDistanceAndTime(t *testing.T) {
	for _, tc := range []struct {
		r     float64
		limit int
	}{{215, 420}, {215.01, 320}, {239.99, 320}} {
		if relayLimit(tc.r) != tc.limit {
			t.Fatal(tc)
		}
	}
	if !relayTime(420, 8, 83) || relayTime(420, 8, 82) || !relayTime(320, 8, 70) || relayTime(320, 8, 69) || relayTime(-1, 8, 2000) || relayTime(1, 0, 100) {
		t.Fatal("travel time rounding")
	}
	w, c := relayFixture()
	for x := 202; x <= 505; x++ {
		w.SetCell(p{x, 411}, game.Cell{Kind: game.Floor})
	}
	var n FlatNav
	n.sync(w, c)
	var f relayField
	f.gen = math.MaxUint32
	f.flood(&n, []int32{int32(n.index(p{18, 411}))}, 480)
	for _, dist := range []int{255, 256, 320, 420, 480, 481} {
		want := dist
		if want > 480 {
			want = -1
		}
		if got := f.steps(n.index(p{18 + dist, 411})); got != want {
			t.Fatal(dist, got)
		}
	}
}

func BenchmarkV18Relay(b *testing.B) {
	for _, kind := range []string{"direct-build", "ring-build", "reuse"} {
		b.Run(kind, func(b *testing.B) {
			w, c := relayFixture()
			if kind == "ring-build" {
				w, c = ringFixture(90)
			}
			var pl Planner
			pl.Decide(context.Background(), w, c)
			n, r := &pl.nav, &pl.relay
			if !r.valid {
				b.Fatal("no target")
			}
			d := dispatch{w: w, nav: n, cfg: c, routes: pl.routes, ends: make(map[p]string), targets: make(map[p]bool)}
			for i, m := range w.Mice {
				d.jobs = append(d.jobs, job{route: pl.routes[m.ID], mouse: m, search: &pl.local[i]})
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				clear(d.ends)
				clear(d.targets)
				for j := range d.jobs {
					d.jobs[j].mode = ""
					if kind != "reuse" {
						d.jobs[j].route.relay = relayRun{}
					}
				}
				d.assignRelay(r)
				if !r.valid {
					b.Fatal("dropped target")
				}
			}
		})
	}
}
