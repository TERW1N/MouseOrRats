package strategy

import (
	"context"
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func TestTwoMiceOnOppositeSidesOfDoor(t *testing.T) {
	inner, door, outer := p{4, 5}, p{5, 5}, p{6, 5}
	a, b := m("outside", 6, 5, 0), m("inside", 4, 5, 0)
	w := ground(0, 0, a, b)
	w.Size = &[2]int{25, 11}
	w.Estimate.Center = p{12, 5}
	w.MouseSpawn = map[string]game.SpawnState{a.ID: game.SpawnOutside, b.ID: game.SpawnInside}
	w.MouseSpawnGroup = map[string]int{a.ID: 1, b.ID: 1}
	w.MouseSpawnStart = map[string]p{a.ID: door, b.ID: {3, 5}}
	for x := 0; x < 25; x++ {
		for y := 0; y < 11; y++ {
			kind := game.Wall
			if y == 5 && x >= 3 && x <= 18 {
				kind = game.Floor
			}
			w.SetCell(p{x, y}, game.Cell{Kind: kind})
		}
	}
	for _, q := range []p{{3, 5}, door} {
		w.SetCell(q, game.Cell{Kind: game.Spawn, SpawnGroup: 1})
	}
	foreign := p{4, 4}
	w.SetCell(foreign, game.Cell{Kind: game.Spawn, SpawnGroup: 2})
	if w.CanMouseStep(a, outer, door) || !w.CanMouseStep(b, inner, door) || w.CanMouseStep(b, inner, foreign) {
		t.Fatal("room access leaked between mice/groups")
	}
	cfg := game.DefaultConfig()
	var nav FlatNav
	nav.sync(w, cfg)
	nav.wave(context.Background(), w)
	if nav.distance(nav.index(inner)) != unreachable || nav.distance(nav.index(outer)) == unreachable {
		t.Fatal("door fixture does not isolate the inner floor in the reverse field")
	}
	var search, bypass localSearch
	d := dispatch{w: w, cfg: cfg, nav: &nav, bypass: &bypass, ends: map[p]string{}}
	for _, tc := range []struct {
		mouse      game.Mouse
		goal       p
		accessible bool
	}{
		{a, inner, false}, {b, outer, true},
	} {
		search.build(&nav, tc.mouse, localRadius, false, false)
		if (search.steps(door) > 0) != tc.accessible {
			t.Fatal("localSearch", tc.mouse.ID, search.steps(door))
		}
		j := job{mouse: tc.mouse, search: &search, mode: "exit", target: tc.goal}
		path := d.gradient(&j, 0)
		if slices.Contains(path, door) != tc.accessible {
			t.Fatal("prefix", tc.mouse.ID, path)
		}
	}
	cmd := func(actions ...game.MouseAction) (game.TickDecision, []string) {
		return rules.ValidateAndSanitize(w, game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: actions}})
	}
	through := []p{door, outer, {7, 5}}
	valid, notes := cmd(game.MouseAction{ID: b.ID, Path: through})
	if len(notes) != 0 || len(valid.Mice) != 1 || !slices.Equal(valid.Mice[0].Path, through) {
		t.Fatal("inside crossing", valid, notes)
	}
	invalid, notes := cmd(game.MouseAction{ID: a.ID, Path: []p{door}})
	if len(notes) == 0 || len(invalid.Mice) != 0 {
		t.Fatal("outside reentry", invalid, notes)
	}
	valid, notes = cmd(game.MouseAction{ID: a.ID, Path: []p{{7, 5}}}, game.MouseAction{ID: b.ID, Path: []p{door, outer, door, inner}})
	if len(notes) == 0 || len(valid.Mice) != 2 || !slices.Equal(valid.Mice[1].Path, through[:2]) {
		t.Fatal("crossed boundary twice", valid, notes)
	}
	// The inner floor has no global distance, and the outer goal is two
	// steps away. With speed one the local plan must advance to the door.
	w.Mice[1].Speed = 1
	planned := new(Planner).Decide(context.Background(), w, cfg)
	if !slices.Equal(planned.Mice[1].Path, []p{door}) {
		t.Fatal("waited in the isolated pocket", planned.Mice)
	}
	w.Mice[1].Speed = b.Speed

	// No outside teammate or long visible corridor is needed to enforce
	// a crossing of a door with known flanking walls.
	w.Mice = []game.Mouse{b}
	w.SetCell(p{7, 5}, game.Cell{Kind: game.Unknown})
	valid, notes = cmd(game.MouseAction{ID: b.ID, Path: []p{door, outer, door}})
	if len(notes) == 0 || len(valid.Mice) != 1 || !slices.Equal(valid.Mice[0].Path, through[:2]) {
		t.Fatal("unobserved corridor beyond door allowed reentry", valid, notes)
	}
	// After a witnessed crossing, traversing fog cannot clear crossed.
	// Try returning to a different room tile without stepping on the
	// witnessed exterior tile for a second time.
	w.SetCell(p{6, 4}, game.Cell{Kind: game.Unknown})
	w.SetCell(p{6, 3}, game.Cell{Kind: game.Unknown})
	w.SetCell(p{5, 2}, game.Cell{Kind: game.Unknown})
	w.SetCell(p{5, 3}, game.Cell{Kind: game.Spawn, SpawnGroup: 1})
	returnPath := []p{door, outer, {6, 4}, {6, 3}, {5, 3}}
	valid, notes = cmd(game.MouseAction{ID: b.ID, Path: returnPath})
	if len(notes) == 0 || len(valid.Mice) != 1 || !slices.Equal(valid.Mice[0].Path, returnPath[:4]) {
		t.Fatal("lost crossing after unconfirmed tiles", valid, notes)
	}
	w.SetCell(p{6, 4}, game.Cell{Kind: game.Wall})
	w.SetCell(p{6, 3}, game.Cell{Kind: game.Wall})
	w.SetCell(p{5, 2}, game.Cell{Kind: game.Wall})
	w.SetCell(p{5, 3}, game.Cell{Kind: game.Wall})
	w.Mice = []game.Mouse{a, b}

	// The only permitted safe escape for B is through the shared door.
	// For A that same landing is illegal even after its immunity expires.
	w.TrapsKnown[inner] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1}
	w.TrapsKnown[outer] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 1}
	w.SetCell(p{3, 5}, game.Cell{Kind: game.Wall})
	w.SetCell(p{7, 5}, game.Cell{Kind: game.Wall})
	escape := d.fallback()
	if slices.Contains(escape.Mice[0].Path, door) || !slices.Contains(escape.Mice[1].Path, door) {
		t.Fatal("fallback", escape.Mice)
	}
	if len(d.escapePath(a, nil)) != 0 || !slices.Contains(d.escapePath(b, nil), door) {
		t.Fatal("escape path crossed wrong side")
	}
	valid, _ = cmd()
	if len(valid.Mice) != 1 || valid.Mice[0].ID != b.ID || !slices.Equal(valid.Mice[0].Path, []p{door}) {
		t.Fatal("rearming", valid.Mice)
	}
}

func Test18522T149BreaksActualReturn(t *testing.T) {
	a, b := p{158, 695}, p{156, 692}
	mouse := m("courier", a[0], a[1], 1)
	mouse.HP, mouse.Facing = 50, game.Up
	w := ground(0, 0, mouse)
	w.Size = &[2]int{823, 823}
	w.Estimate = game.Estimate{Valid: true, Center: p{411, 411}, Radius: 411}
	// Known floor and walls around the recorded turn-149 endpoints.
	rows := []string{
		"#?????????..????????", "........#?..????????", "??????????..????????", "??????????..????????",
		"?##??###??..????????", "........#?..????????", "........#?..#???????", "####??..#?..#???????",
		"#?????..?#..#?????##", ".???#...........##..", "?.??#...........##..", "??.?#....####????#..",
		"???.##############..", "????.????#......#...", "?????.???#......#...", "##????#??#..????#...",
	}
	for y, row := range rows {
		for x, ch := range row {
			if ch == '?' {
				continue
			}
			kind := game.Floor
			if ch == '#' {
				kind = game.Wall
			}
			w.SetCell(p{149 + x, 686 + y}, game.Cell{Kind: kind})
		}
	}
	var pl Planner
	cfg := game.DefaultConfig()
	for i, q := range []p{a, b, a, b} {
		w.TurnNo, w.Mice[0].Position = 146+i, q
		w.Visits[q] = w.TurnNo
		d := pl.Decide(context.Background(), w, cfg)
		if i == 3 {
			d, notes := rules.ValidateAndSanitize(w, d)
			if len(notes) != 0 || len(d.Mice) != 1 || len(d.Mice[0].Path) == 0 {
				t.Fatal("expected a legal detour", d, notes)
			}
			path := d.Mice[0].Path
			if end := path[len(path)-1]; end == a || end == b {
				t.Fatal("continued the observed pair", path)
			}
		}
	}
}

func Test18522PingPongNeedsTwoPairsWithoutProgress(t *testing.T) {
	a, b, c := p{10, 10}, p{15, 10}, p{12, 15}
	for _, tc := range []struct {
		name           string
		ends           []p
		discover, loot int
		want           bool
	}{
		{"ball retreat", []p{a, b, a}, -1, -1, false},
		{"pause before retreat A,A,B,A", []p{a, a, b, a}, -1, -1, false},
		{"two pairs", []p{a, b, a, b}, -1, -1, true},
		{"changed predecessor", []p{c, b, a, b}, -1, -1, false},
		{"new cell", []p{a, b, a, b}, 1, -1, false},
		{"new loot", []p{a, b, a, b}, -1, 3, false},
		{"period three", []p{a, b, c, a}, -1, -1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ground(0, 0, m("a", 10, 10, 0))
			w.Size = &[2]int{41, 41}
			var pl Planner
			for i, end := range tc.ends {
				w.TurnNo = 146 + i
				w.Mice[0].Position = end
				if i == tc.discover {
					w.SetCell(p{13, 12}, game.Cell{Kind: game.Floor})
				}
				if i == tc.loot {
					w.Mice[0].Pocket.Coins++
				}
				pl.syncRoutes(w)
				pl.nav.sync(w, game.DefaultConfig())
				r := pl.routes["a"]
				if got := r.escapeUntil > w.TurnNo || r.blocked[a] > w.TurnNo; got != (tc.want && i == len(tc.ends)-1) {
					t.Fatal(w.TurnNo, r.escapeUntil, r.blocked)
				}
				if !tc.want && r.skipLootUntil > w.TurnNo {
					t.Fatal("false loop disabled loot", w.TurnNo, r.skipLootUntil)
				}
				if tc.name == "two pairs" && i == 3 && r.blocked[a] <= w.TurnNo {
					t.Fatal("immediate return still an eligible landing")
				}
			}
		})
	}
}
