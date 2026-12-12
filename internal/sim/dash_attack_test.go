package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/strategy"
	"datsescape/internal/world"
)

// Use the real seven-mouse snapshot, personal FOV, wire format and phase
// order. Test both boosted limits with exactly one cheese available.
func TestPlannerDashSpeed8ThroughEngine(t *testing.T) {
	for _, mode := range []string{game.CombatRingHunter, game.CombatHybrid} {
		for _, tc := range []struct{ boots, cheese, steps int }{{0, 0, 11}, {1, 0, 13}, {0, 1, 14}, {1, 1, 16}} {
			t.Run(fmt.Sprintf("%s/boost%t/path%d", mode, tc.cheese == 1, tc.steps+1), func(t *testing.T) {
				o := ProfileDefaults(ProfileFinals7S8)
				o.Diameter, o.Teams, o.Densities = 201, 2, Densities{}
				e, err := NewEngine(o, 1, nil)
				if err != nil {
					t.Fatal(err)
				}
				u, v := &e.roster(0)[0], &e.roster(1)[0]
				lane := make([]point, tc.steps+2)
				for i := range lane {
					lane[i] = point{60 + i, 100}
					e.board.carve(lane[i])
				}
				for i, m := range []*unit{u, v} {
					delete(e.occ, m.Position)
					m.Position, m.Facing = lane[i*(tc.steps+1)], game.Right
					e.occ[m.Position] = e.ids[m.ID]
				}
				e.board.loose[u.Position] = game.Inventory{Pocket: game.Pocket{Cheese: tc.cheese}, Equipment: game.Equipment{Boots: tc.boots}}
				step(e)
				u.ImmunityTurns = 7
				v.HP, v.Pocket.Coins, v.DashCooldown = 20, 2, 3
				s := e.Snapshot(0)
				if len(s.Mice) != 7 || len(s.Enemy) != 1 || !slices.Contains(s.Enemy[0].SeenBy, u.ID) || u.Speed != 8+2*tc.boots {
					t.Fatal("bad lane", u.Mouse, s.Enemy)
				}
				var tracker world.Tracker
				cfg := game.DefaultConfig()
				cfg.CombatMode = mode
				tracker.Update(s, virtualTime(e.turn), virtualTime(e.last+1), cfg)
				w := &tracker.World
				raw := new(strategy.Planner).Decide(context.Background(), w, cfg)
				d, notes := rules.ValidateAndSanitize(w, raw)
				i := slices.IndexFunc(d.Mice, func(a game.MouseAction) bool { return a.ID == u.ID })
				if i < 0 || len(notes) != 0 {
					t.Fatal(d, notes, w.MouseSpawn[u.ID])
				}
				a := d.Mice[i]
				if a.Target != v.ID || a.Boost != (tc.cheese == 1) || !slices.Equal(a.Path, lane[1:]) {
					t.Fatal(a, w.MouseSpawn[u.ID], w.Grid[u.Position])
				}
				wire, err := json.Marshal(d.Command)
				if err != nil {
					t.Fatal(err)
				}
				var cmd game.Command
				if err := json.Unmarshal(wire, &cmd); err != nil {
					t.Fatal(err)
				}
				if u.Pocket.Cheese != tc.cheese || cmd.Mice[i].Boost != (tc.cheese == 1) || len(cmd.Mice[i].Path) != tc.steps+1 || cmd.Mice[i].Target != v.ID {
					t.Fatal("wire", cmd.Mice[i], u.Pocket)
				}
				tracker.Remember(cmd)
				e.Step([]game.Command{cmd})
				r := e.teams[0].moves[0]
				if e.teams[0].Invalid != 0 || e.teams[0].Kills != 1 || v.live || u.Position != lane[tc.steps] ||
					u.Facing != game.Right || u.ImmunityTurns != 0 || u.DashCooldown != 3 || u.Pocket.Cheese != 0 || !r.Completed || r.Action != "dash" || r.Steps != tc.steps || r.Requested != tc.steps+1 {
					t.Fatal(r, u.Mouse, v.Mouse, e.teams[0].Stats)
				}
				tracker.Update(e.Snapshot(0), virtualTime(e.turn), virtualTime(e.last+1), cfg)
				if !w.OwnSafe[u.Position] || w.OwnSafe[v.Position] {
					t.Fatal("incorrect travel evidence", w.OwnSafe)
				}
			})
		}
	}
}

// Validate the focus geometry against Engine.Step, including the simultaneous
// dash phase where every strike ends at a different neighbor of the victim.
func TestCombatFocusThroughEngine(t *testing.T) {
	for _, mode := range []string{game.CombatRingHunter, game.CombatHybrid} {
		o := ProfileDefaults(ProfileFinals7S8)
		o.Diameter, o.Teams, o.Densities = 201, 2, Densities{}
		e, err := NewEngine(o, 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		// A first-turn observer must treat fresh mice at the rim as
		// spawn occupants. This is an encounter after leaving the room.
		step(e)
		center := point{175, 100}
		for dx := -12; dx <= 12; dx++ {
			for dy := -12; dy <= 12; dy++ {
				e.board.carve(center.Add(point{dx, dy}))
			}
		}
		position := func(u *unit, q point, dir game.Dir) {
			delete(e.occ, u.Position)
			u.Position, u.Facing = q, dir
			e.occ[q] = e.ids[u.ID]
		}
		for i, dir := range []game.Dir{game.Right, game.Down, game.Up} {
			q := center
			for range 6 {
				q = q.Sub(dir.Delta())
			}
			position(&e.roster(0)[i], q, dir)
		}
		v := &e.roster(1)[0]
		position(v, center, game.Right)
		v.DashCooldown = 3
		cfg := game.DefaultConfig()
		cfg.CombatMode = mode
		var tr world.Tracker
		tr.Update(e.Snapshot(0), virtualTime(e.turn), virtualTime(e.last+1), cfg)
		w := &tr.World
		d, notes := rules.ValidateAndSanitize(w, new(strategy.Planner).Decide(context.Background(), w, cfg))
		if len(notes) > 0 {
			t.Fatal(notes)
		}
		stops := map[point]bool{}
		for _, a := range d.Mice {
			if a.Target == v.ID {
				stops[a.Landing(e.units[e.ids[a.ID]].Position)] = true
			}
		}
		if len(stops) != 3 {
			t.Fatalf("%s stops=%v actions=%+v enemies=%v", mode, stops, d.Mice, w.Enemy)
		}
		e.Step([]game.Command{d.Command})
		if v.live || e.teams[0].Kills != 1 || e.teams[0].Invalid != 0 {
			t.Fatal(mode, v, e.teams[0].Stats)
		}
	}
}
