package sim

import (
	"fmt"
	"slices"
	"testing"

	"datsescape/internal/game"
)

func TestSpeed8Profile(t *testing.T) {
	want := ProfileDefaults(ProfileFinals7)
	want.Profile = "live-finals-7x7-s8"
	want.Rules.BaseSpeed, want.Rules.BaseDash = 8, 11
	got := ProfileDefaults(ProfileFinals7S8)
	if got != want || !IsFinals(got.Profile) || !IsSquad7(got.Profile) {
		t.Fatalf("new profile differs from seven-mouse defaults: %+v", got)
	}
	if err := got.validate(1); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []string{"default", "live", "live-hard", "live-finals", ProfileFinals7} {
		e := Engine{rules: ProfileDefaults(profile).Rules}
		if e.baseSpeed() != 5 || e.baseDash() != 8 {
			t.Fatalf("changed legacy limits for %s", profile)
		}
	}
	e := Engine{rules: Rules{BaseSpeed: -1, BaseDash: -1}}
	if e.baseSpeed() != 5 || e.baseDash() != 8 {
		t.Fatal("negative limits must select legacy defaults")
	}
}

func TestSpeed8SquadLeavesRoom(t *testing.T) {
	// Keep the exit beyond 12 turns of walking, so an early evacuation
	// cannot be mistaken for a missing member of the starting squad.
	testSquad7Doors(t, ProfileFinals7S8, 301, 8)
}

// Leave both generated squads intact. Move one mouse from each to a clear
// sightline away from the exit without changing their speed or equipment.
func speed8Lane(t *testing.T, profile string, n int) (*Engine, *unit, *unit, []point) {
	t.Helper()
	o := ProfileDefaults(profile)
	o.Diameter, o.Teams, o.Densities = 101, 2, Densities{}
	e, err := NewEngine(o, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	lane := make([]point, n+1)
	for i := range lane {
		lane[i] = point{40 + i, 40}
		e.board.carve(lane[i])
	}
	u, v := &e.roster(1)[0], &e.roster(0)[0]
	for i, m := range []*unit{u, v} {
		delete(e.occ, m.Position)
		m.Position, m.Facing = lane[i*n], game.Right
		e.occ[m.Position] = e.ids[m.ID]
	}
	return e, u, v, lane[1:]
}

func TestSpeed8WalkingLimits(t *testing.T) {
	for _, speed := range []int{8, 10} {
		e, u, _, path := speed8Lane(t, ProfileFinals7S8, 12)
		start := u.Position
		if speed == 10 {
			e.board.loose[start] = game.Inventory{Equipment: game.Equipment{Boots: 1}}
			step(e)
		}
		step(e, move(u, path[:speed+1]...))
		if u.Speed != speed || e.teams[1].Invalid != 1 || u.Position != start {
			t.Fatalf("speed %d: extra step accepted, mouse %+v", speed, u.Mouse)
		}
		step(e, move(u, path[:speed]...))
		if e.teams[1].Invalid != 1 || u.Position != path[speed-1] {
			t.Fatalf("speed %d: legal move failed, mouse %+v", speed, u.Mouse)
		}
	}
}

func TestSpeed8Dashes(t *testing.T) {
	for _, tc := range []struct {
		profile                      string
		boots, cheese, speed, length int
	}{
		{ProfileFinals7S8, 0, 0, 8, 12},
		{ProfileFinals7S8, 1, 0, 10, 14},
		{ProfileFinals7S8, 0, 1, 8, 15},
		{ProfileFinals7S8, 1, 1, 10, 17},
		{ProfileFinals7, 0, 0, 5, 9},
		{ProfileFinals7, 1, 0, 7, 11},
		{ProfileFinals7, 0, 1, 5, 12},
		{ProfileFinals7, 1, 1, 7, 14},
	} {
		for _, extra := range []int{0, 1} {
			n := tc.length + extra
			t.Run(fmt.Sprintf("%s/boots%d/cheese%d/path%d", tc.profile, tc.boots, tc.cheese, n), func(t *testing.T) {
				e, u, v, path := speed8Lane(t, tc.profile, n)
				start := u.Position
				if tc.boots > 0 {
					e.board.bags[start] = []bag{{Inventory: game.Inventory{Equipment: game.Equipment{Boots: 1}}}}
				}
				if tc.cheese > 0 {
					e.board.loose[start] = game.Inventory{Pocket: game.Pocket{Cheese: 1}}
				}
				step(e)
				if u.Speed != tc.speed || u.Equipment.Boots != tc.boots || u.Pocket.Cheese != tc.cheese {
					t.Fatalf("unexpected pickup: %+v", u.Mouse)
				}
				s := e.Snapshot(1)
				if len(s.Enemy) == 0 || s.Enemy[0].ID != v.ID || !slices.Contains(s.Enemy[0].SeenBy, u.ID) {
					t.Fatal("target must be visible even one step beyond reach")
				}
				boost := tc.cheese > 0
				var r finalsRival
				r.observe(s)
				a, ok := r.strikePath(u.Mouse, s.Enemy[0])
				if ok != (extra == 0) || ok && (a.Boost != boost || !slices.Equal(a.Path, path)) {
					t.Fatalf("rival path: %+v, ok=%t", a, ok)
				}
				step(e, game.MouseAction{ID: u.ID, Target: v.ID, Boost: boost, Path: path})
				team := e.teams[1]
				if extra == 0 {
					if team.Invalid != 0 || u.Position != path[n-2] || v.HP != 50 || u.Pocket.Cheese != 0 || team.moves[0].Steps != n-1 {
						t.Fatalf("legal dash failed: %+v, target HP %d", team.moves, v.HP)
					}
				} else if team.Invalid != 1 || u.Position != start || v.HP != 100 || u.Pocket.Cheese != tc.cheese || u.DashCooldown != 0 {
					t.Fatalf("overlong dash was not rejected cleanly: %+v", team.moves)
				}
			})
		}
	}
}
