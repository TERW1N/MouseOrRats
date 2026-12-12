package sim

import (
	"slices"
	"testing"

	"datsescape/internal/game"
)

func TestHardStaggeredFormation(t *testing.T) {
	a, err := generateProfile(823, 4, 42, Densities{}, nil, "live-hard")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range a.rooms {
		if len(r.hardSlots) == 0 {
			continue
		}
		group := a.spawn(r.hardSlots[0])
		in := point{}
		for _, dir := range game.Directions {
			p := r.door.Add(dir.Delta())
			if a.open(p) && a.spawn(p) == group {
				in = r.door.Sub(p)
				break
			}
		}
		if in == (point{}) {
			t.Fatal("staggered room not anchored to door")
		}
		side := point{-in[1], in[0]}
		at := func(d, lane int) point {
			return r.door.Add(point{in[0]*(d-1) + side[0]*lane, in[1]*(d-1) + side[1]*lane})
		}
		want := []point{at(0, -2), at(0, 1), at(0, -4), at(0, 3), at(-1, 4)}
		a.rooms = []room{r}
		e := newEngine(a, 42, 900, []string{"our-0"}, 1, DefaultRules())
		for _, u := range e.units {
			if !slices.Contains(want, u.Position) {
				t.Fatalf("unexpected initial point %v, expected %v", u.Position, want)
			}
		}
		if len(e.occ) != 5 {
			t.Fatal("placement duplicated or absent")
		}
		// Walk the mouse from the near end of the front row to the
		// adjacent door. The unoccupied middle tiles are still spawn
		// tiles and crossing the door grants immunity.
		var u *unit
		for i := range e.units {
			if e.units[i].Position == at(0, 1) {
				u = &e.units[i]
				break
			}
		}
		if u == nil {
			t.Fatal("front-row slot missing")
		}
		step(e, move(u, at(0, 0), r.door))
		if u.Position != r.door || u.ImmunityTurns != 4 {
			t.Fatalf("did not exit staggered room: %+v", u)
		}
		return
	}
	t.Fatal("no staggered room")
}
