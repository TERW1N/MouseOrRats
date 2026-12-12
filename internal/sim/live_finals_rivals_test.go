package sim

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"datsescape/internal/game"
)

func finalsRoom(size int, names []string) *Engine {
	a := newArena(size)
	a.finals, a.live, a.hard = true, true, true
	return newEngine(a, 42, 900, names, 1, DefaultRules())
}

func TestFinalsMirrorLobby(t *testing.T) {
	o := ProfileDefaults("live-finals")
	if o.FinalsMirrors != 0 {
		t.Fatal("unrequested mirrors")
	}
	o.Teams, o.Diameter, o.FinalsMirrors = 19, 161, 15
	for _, tc := range []struct {
		profile string
		mirrors int
		ok      bool
	}{
		{"live-finals", -1, false}, {"live-finals", 18, true}, {"live-finals", 19, false}, {"live-hard", 1, false}, {"live", 1, false}, {"default", 1, false},
	} {
		v := o
		v.Profile, v.FinalsMirrors = tc.profile, tc.mirrors
		if (v.validate(1) == nil) != tc.ok {
			t.Fatal(tc)
		}
	}
	cfg := game.DefaultConfig()
	cfg.CarryThreshold = 3
	m, err := newMatch(o, []game.Config{cfg}, nil, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.engine.our != 1 || len(m.bots) != 1 || len(m.mirrors) != 15 || len(m.finals) != 3 || len(m.rivals) != 0 {
		t.Fatal("incorrect opponent allocation")
	}
	names := profileTeamNames(o, 1)
	if !slices.Equal(names[16:], []string{"mid_camper-0", "edge_hunter-0", "center_pack-0"}) {
		t.Fatal(names)
	}
	// Force a common approach to the 5x5 exit; this tests actual planner
	// and collision behavior, not the probability of reaching this state.
	e := finalsRoom(o.Diameter, names)
	m.engine = e
	for dy := -12; dy <= 12; dy++ {
		for dx := -12; dx <= 12; dx++ {
			e.board.carve(e.board.center.Add(point{dx, dy}))
		}
	}
	for i := range m.mirrors {
		if names[i+1] != fmt.Sprintf("mirror-%d", i) || !reflect.DeepEqual(m.bots[0].cfg, m.mirrors[i].cfg) {
			t.Fatal(i)
		}
		f := game.Directions[i%4]
		d := f.Delta()
		k := i/4 - 2
		p := e.board.center.Add(point{-5*d[0] - k*d[1], -5*d[1] + k*d[0]})
		u := mouse(e, (i+1)*squad, p, f)
		u.Pocket.Coins = 4
		u.DashCooldown = 3
	}
	if err := m.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	sides, delivered := map[game.Dir]bool{}, 0
	for i := range m.mirrors {
		ti := i + 1
		b := &m.mirrors[i]
		u := e.units[ti*squad]
		if len(b.tracker.World.Mice) != 1 || b.tracker.World.Mice[0].ID != u.ID || e.teams[ti].Invalid != 0 {
			t.Fatal(i, b.tracker.World.Mice, e.teams[ti].Invalid)
		}
		cmd := m.commands[ti]
		if len(cmd.Mice) == 1 && len(cmd.Mice[0].Path) > 0 {
			path := cmd.Mice[0].Path
			if e.board.exit(path[len(path)-1]) {
				sides[game.Directions[i%4]] = true
			}
		}
		delivered += e.teams[ti].DeliveredCoins
		key := point{i, 0}
		b.tracker.World.Visits[key] = 100
		for j := range m.mirrors {
			if j != i && m.mirrors[j].tracker.World.Visits[key] != 0 {
				t.Fatalf("shared memory: %d -> %d", i, j)
			}
		}
		if m.bots[0].tracker.World.Visits[key] != 0 {
			t.Fatal("shared primary memory")
		}
	}
	if len(sides) != 4 || delivered != 60 {
		t.Fatal(sides, delivered, m.commands)
	}
	t.Logf("15 independent mirror planners, %d approach sides, %d coins delivered in one turn", len(sides), delivered)
}

func TestFinalsCenterPair(t *testing.T) {
	for _, tc := range []string{"pickup", "turn", "armor", "heal", "immune", "capacity", "seenBy", "cooldown"} {
		t.Run(tc, func(t *testing.T) {
			e := finalsRoom(101, []string{"our-0", "center_pack-0"})
			for x := 30; x <= 50; x++ {
				for y := 42; y <= 58; y++ {
					e.board.carve(point{x, y})
				}
			}
			v := mouse(e, 0, point{42, 50}, game.Right)
			v.HP, v.Pocket.Coins = 75, 4
			a := mouse(e, 5, point{38, 50}, game.Right)
			b := mouse(e, 6, point{42, 46}, game.Down)
			loot := mouse(e, 7, point{42, 54}, game.Up)
			loot.DashCooldown = 2
			switch tc {
			case "armor":
				v.Equipment.Armor = 1
			case "heal":
				v.Pocket.Cheese = 1
			case "immune":
				v.ImmunityTurns = 1
			case "capacity":
				loot.Pocket.Coins = 5
			case "cooldown":
				b.DashCooldown = 1
			case "seenBy":
				b.Facing = game.Up
			}
			r := finalsRival{kind: centerPack}
			cmd := r.decide(e.Snapshot(1), nil)
			if tc != "pickup" && tc != "turn" {
				for _, act := range cmd.Mice {
					if act.Target != "" || len(act.Path) > 0 && act.Path[len(act.Path)-1] == v.Position {
						t.Fatal("unjustified strike or collection", cmd)
					}
				}
				return
			}
			if len(cmd.Mice) != 3 || cmd.Mice[0].ID != a.ID || cmd.Mice[1].ID != b.ID || cmd.Mice[0].Target != v.ID || cmd.Mice[1].Target != v.ID {
				t.Fatal(cmd)
			}
			l := cmd.Mice[2]
			if l.ID != loot.ID || l.Target != "" || l.Boost || len(l.Path) == 0 || l.Path[len(l.Path)-1] != v.Position {
				t.Fatal(l)
			}
			if tc == "turn" {
				cmd.Mice = append(cmd.Mice, game.MouseAction{ID: v.ID, Facing: game.Left})
			}
			step(e, cmd.Mice...)
			if e.teams[1].Invalid != 0 || a.Position != (point{41, 50}) || b.Position != (point{42, 49}) || a.DashCooldown != 3 || b.DashCooldown != 3 {
				t.Fatal(*a, *b, e.teams[1].moves)
			}
			if tc == "turn" {
				if !v.live || v.HP != 25 || loot.Pocket.Coins != 0 || loot.Position == v.Position || e.teams[1].moves[2].Reason != "collision" {
					t.Fatal(*v, *loot, e.teams[1].moves)
				}
			} else if v.live || e.teams[1].Kills != 1 || loot.Position != v.Position || loot.Pocket.Coins != 4 || e.teams[1].PickedCoins != 4 || len(e.board.bags[v.Position]) != 0 {
				t.Fatal(*v, *loot, e.teams[1].moves)
			}
		})
	}
}

// Same map, same camper, same current courier view. Only the courier's
// earlier observation of the northern route differs. Courier choices below
// are scripted counterfactuals, NOT changes to (or claims about) the bot.
func TestFinalsCamperKnownBypass(t *testing.T) {
	for _, seen := range []bool{false, true} {
		t.Run(fmt.Sprintf("observed_%t", seen), func(t *testing.T) {
			e := finalsRoom(501, []string{"our-0", "mid_camper-0"})
			for x := 119; x <= 127; x++ {
				e.board.carve(point{x, 250})
				e.board.carve(point{x, 248})
			}
			e.board.carve(point{119, 249})
			e.board.carve(point{127, 249})
			u := mouse(e, 0, point{119, 250}, game.Right)
			u.HP, u.Pocket.Coins = 35, 3
			c := mouse(e, 5, point{125, 250}, game.Left)
			c.HP, c.DashCooldown = 20, 1
			r := finalsRival{kind: midCamper}
			visible := e.Snapshot(0)
			if len(visible.Enemy) != 1 || slices.Contains(visible.Cells, point{124, 248}) {
				t.Fatal("invalid common observation", visible)
			}
			known := slices.Clone(visible.Cells)
			if seen {
				// Prior FoV along the other lane, not oracle access to the map.
				for _, prior := range []game.Mouse{
					{Position: point{119, 248}, Facing: game.Right},
					{Position: point{127, 248}, Facing: game.Down},
				} {
					for _, p := range e.vision(prior) {
						if e.board.open(p) {
							known = append(known, p)
						}
					}
				}
			}
			bypass := []point{{119, 249}, {119, 248}, {120, 248}, {121, 248}, {122, 248}, {123, 248}, {124, 248}, {125, 248}, {126, 248}, {127, 248}, {127, 249}, {127, 250}}
			available := true
			for _, p := range bypass {
				if !slices.Contains(known, p) {
					available = false
				}
			}
			if seen != available {
				t.Fatal("wrong evidence for route", known)
			}
			cmd := r.decide(e.Snapshot(1), nil)
			if r.post(c.Position) != game.Left || len(cmd.Mice) != 0 {
				t.Fatal("not holding observed throat", cmd)
			}
			if available {
				for len(bypass) > 0 {
					n := min(u.Speed, len(bypass))
					if len(cmd.Mice) != 0 {
						t.Fatal("attack through wall", cmd)
					}
					step(e, move(u, bypass[:n]...))
					bypass = bypass[n:]
					cmd = r.decide(e.Snapshot(1), nil)
				}
				if !c.live || u.HP != 35 || u.Position != (point{127, 250}) {
					t.Fatal(*c, *u)
				}
			} else {
				step(e, move(u, point{120, 250}, point{121, 250}, point{122, 250}, point{123, 250}, point{124, 250}))
				cmd = r.decide(e.Snapshot(1), nil)
				if len(cmd.Mice) != 1 || cmd.Mice[0].Target != u.ID {
					t.Fatal("no attack on exposed courier", cmd)
				}
				// Adjacent zero-travel dashes both land. Removing the camper
				// does not cancel its own simultaneous 20-point frontal hit.
				step(e, cmd.Mice[0], attack(u, c))
				if c.live || u.HP != 15 || e.teams[0].Kills != 1 {
					t.Fatal(*c, *u)
				}
				step(e, move(u, point{125, 250}, point{126, 250}, point{127, 250}))
			}
			if u.Position != (point{127, 250}) || u.Pocket.Coins != 3 || e.teams[0].Invalid+e.teams[1].Invalid != 0 {
				t.Fatal(*u)
			}
		})
	}
}

func TestFinalsCamperEmptyScout(t *testing.T) {
	e := finalsRoom(501, []string{"our-0", "mid_camper-0"})
	for x := 119; x <= 127; x++ {
		e.board.carve(point{x, 250})
	}
	scout := mouse(e, 0, point{119, 250}, game.Left)
	camper := mouse(e, 5, point{125, 250}, game.Left)
	r := finalsRival{kind: midCamper}
	cmd := r.decide(e.Snapshot(1), nil)
	if len(cmd.Mice) != 1 || cmd.Mice[0].Target != scout.ID {
		t.Fatal(cmd)
	}
	step(e, cmd.Mice...)
	if e.teams[1].Invalid != 0 || scout.HP != 50 || camper.Position != (point{120, 250}) {
		t.Fatal(*scout, *camper)
	}
}

func TestFinalsEdgeImmunity(t *testing.T) {
	e := finalsRoom(501, []string{"our-0", "edge_hunter-0"})
	for x := 20; x <= 36; x++ {
		e.board.carve(point{x, 250})
	}
	u := mouse(e, 0, point{29, 250}, game.Right)
	h := mouse(e, 5, point{24, 250}, game.Up)
	h.ImmunityTurns, u.ImmunityTurns = 3, 1
	r := finalsRival{kind: edgeHunter}
	// The hunter observes the victim sideways; turn now, don't waste a dash.
	cmd := r.decide(e.Snapshot(1), nil)
	if len(cmd.Mice) != 1 || cmd.Mice[0].Facing != game.Right || cmd.Mice[0].Target != "" {
		t.Fatal(cmd)
	}
	step(e, cmd.Mice...)
	if u.HP != 100 || u.ImmunityTurns != 0 || h.ImmunityTurns != 2 || h.DashCooldown != 0 {
		t.Fatal(*h, *u)
	}
	cmd = r.decide(e.Snapshot(1), nil)
	if len(cmd.Mice) != 1 || cmd.Mice[0].Target != u.ID {
		t.Fatal(cmd)
	}
	step(e, cmd.Mice...)
	if u.HP != 50 || h.ImmunityTurns != 0 || h.DashCooldown != 3 || e.teams[1].Invalid != 0 {
		t.Fatal(*h, *u)
	}
}

func TestFinalsHiddenStateInvariance(t *testing.T) {
	run := func(hidden bool) ([]game.Snapshot, []game.Command) {
		t.Helper()
		names := []string{"our-0", "mirror-0", "mid_camper-0", "edge_hunter-0", "center_pack-0"}
		e := finalsRoom(201, names)
		for x := 20; x <= 115; x++ {
			for y := 60; y <= 140; y++ {
				e.board.carve(point{x, y})
			}
		}
		for i := 1; i < len(names); i++ {
			mouse(e, i*squad, point{48, 50 + i*20}, game.Right)
		}
		if hidden {
			// All rival FoVs face right. A hidden ball from the rear
			// would affect an omniscient movement forecast this turn.
			for i := 1; i < len(names); i++ {
				p := point{47, 50 + i*20}
				e.board.balls = append(e.board.balls, ball{pos: p, facing: game.Right})
				e.board.loose[p] = game.Inventory{Pocket: game.Pocket{Coins: 3}}
				e.board.floor[e.board.index(p.Sub(point{3, 0}))] = false
				mouse(e, i-1, p.Sub(point{2, 0}), game.Right).Pocket.Coins = 4
			}
		}
		e.board.distances()
		o := ProfileDefaults("live-finals")
		o.Diameter, o.Teams, o.FinalsMirrors = 201, len(names), 1
		m, err := newMatch(o, []game.Config{game.DefaultConfig()}, nil, -1, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.engine = e
		var views []game.Snapshot
		for i := 1; i < len(names); i++ {
			views = append(views, e.Snapshot(i))
		}
		if err := m.step(context.Background()); err != nil {
			t.Fatal(err)
		}
		return views, m.commands[1:]
	}
	views, cmd := run(false)
	other, changed := run(true)
	if !reflect.DeepEqual(views, other) {
		t.Fatal("invalid fixture: hidden state changed the observation")
	}
	if !reflect.DeepEqual(cmd, changed) {
		t.Fatal("command depends on unobserved state", cmd, changed)
	}
}
