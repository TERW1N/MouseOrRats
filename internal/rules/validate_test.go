package rules

import (
	"slices"
	"testing"

	"datsescape/internal/game"
)

type p = game.Point

func validate(w *game.World, a ...game.MouseAction) (game.TickDecision, []string) {
	return ValidateAndSanitize(w, game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: a}})
}
func TestSanitizePath(t *testing.T) {
	w := game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 4, Mice: []game.Mouse{{ID: "m", HP: 100, Position: p{0, 0}, Speed: 2}}}, Grid: game.Grid{
		p{0, 1}: {Kind: game.Wall}, p{-1, 0}: {Kind: game.Spawn, SpawnGroup: 2}},
		TrapsKnown: map[p]game.Trap{p{0, -1}: {ActiveAgainTurn: 4}}}
	for _, c := range []struct {
		name       string
		path, keep []p
	}{
		{"diagonal", []p{{1, 1}}, nil}, {"gap", []p{{1, 0}, {3, 0}}, []p{{1, 0}}},
		{"speed", []p{{1, 0}, {2, 0}, {3, 0}}, []p{{1, 0}, {2, 0}}},
		{"wall", []p{{0, 1}}, nil}, {"foreign spawn", []p{{-1, 0}}, nil}, {"active trap", []p{{0, -1}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, notes := validate(&w, game.MouseAction{ID: "m", Path: c.path})
			var path []p
			if len(d.Mice) > 0 {
				path = d.Mice[0].Path
			}
			if len(notes) == 0 || !slices.Equal(path, c.keep) {
				t.Fatal(path, notes)
			}
		})
	}
	w.Grid[p{0, 0}] = game.Cell{Kind: game.Spawn, SpawnGroup: 2}
	d, notes := validate(&w, game.MouseAction{ID: "m", Path: []p{{-1, 0}, {-2, 0}}})
	if len(notes) != 0 || len(d.Mice[0].Path) != 2 {
		t.Fatal(d, notes)
	}
	d, notes = validate(&w, game.MouseAction{ID: "m", Path: []p{{1, 0}, {0, 0}}})
	if len(notes) == 0 || len(d.Mice[0].Path) != 1 {
		t.Fatal("spawn reentry", d, notes)
	}
}
func TestSanitizeIDsModesAndStaleTurn(t *testing.T) {
	w := game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 5, Mice: []game.Mouse{{ID: "ok", HP: 100, Speed: 2}, {ID: "dead", HP: 0}}}}
	for _, a := range []game.MouseAction{
		{ID: "missing", Heal: 1}, {ID: "dead", Facing: game.Up}, {ID: "ok", Heal: 1}, {ID: "ok", Facing: "sideways"}, {ID: "ok", Facing: game.Up, Path: []p{{1, 0}}},
		{ID: "ok", Target: "enemy", Path: []p{{1, 0}}}, {ID: "ok", Boost: true},
	} {
		d, n := validate(&w, a)
		if len(n) == 0 || len(d.Mice) != 0 {
			t.Fatal(d, n)
		}
	}
	d, n := validate(&w, game.MouseAction{ID: "ok", Equip: []string{"boots", "unknown"}}, game.MouseAction{ID: "ok", Facing: game.Up})
	if len(n) != 2 || len(d.Mice) != 1 || !slices.Equal(d.Mice[0].Equip, []string{"boots"}) {
		t.Fatal(d, n)
	}
	d, n = ValidateAndSanitize(&w, game.TickDecision{Command: game.Command{TurnNo: 4, RoundID: "r", Recall: true}})
	if len(n) == 0 || d.TurnNo != 5 || d.Recall {
		t.Fatal(d, n)
	}
}
func TestEndpointConflictsIncludingStationaryAndCascade(t *testing.T) {
	w := game.World{Snapshot: game.Snapshot{Mice: []game.Mouse{
		{ID: "a", HP: 100, Position: p{0, 0}, Speed: 3}, {ID: "b", HP: 100, Position: p{1, 1}, Speed: 3}, {ID: "c", HP: 100, Position: p{2, 0}, Speed: 1},
	}}}
	d, n := validate(&w, game.MouseAction{ID: "a", Path: []p{{1, 0}, {2, 0}}}, game.MouseAction{ID: "b", Path: []p{{1, 0}}})
	if len(n) != 2 || len(d.Mice) != 1 || d.Mice[0].Path[0] != (p{1, 0}) {
		t.Fatal(d, n)
	}
}
