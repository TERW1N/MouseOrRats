package rules

import (
	"slices"
	"testing"

	"datsescape/internal/game"
)

func TestN25TransitLandingAndRepeatedShortening(t *testing.T) {
	for _, kind := range []string{"hatch", "teleport"} {
		w := game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 25, Size: &[2]int{6, 1}, Mice: []game.Mouse{{ID: "a", HP: 100, Speed: 5}}}, Grid: make(game.Grid), TrapsKnown: make(map[p]game.Trap)}
		for x := 0; x < 6; x++ {
			w.Grid[p{x, 0}] = game.Cell{Kind: game.Floor}
		}
		full := []p{{1, 0}, {2, 0}, {3, 0}, {4, 0}}
		for _, q := range full[1:3] {
			w.TrapsKnown[q] = game.Trap{Type: kind, ActiveAgainTurn: 26}
		}
		check := func(path, want []p) {
			t.Helper()
			d, _ := validate(&w, game.MouseAction{ID: "a", Path: path})
			var got []p
			if len(d.Mice) > 0 {
				got = d.Mice[0].Path
			}
			if !slices.Equal(got, want) {
				t.Fatalf("%s T%d: %v => %v, want %v", kind, w.TurnNo, path, got, want)
			}
		}
		check(full, full)
		check(full[:3], full[:1])
		w.Mice = append(w.Mice, game.Mouse{ID: "stationary", Position: full[3], HP: 100})
		check(full, full[:1])
		w.TurnNo = 24
		check(full[:3], full[:3])
		w.TurnNo = 26
		check(full, full[:1])
	}
}

func TestForcedHatchOnlyAfterSafeStopsExhausted(t *testing.T) {
	start, hatch, far := p{0, 0}, p{1, 0}, p{2, 0}
	for _, tc := range []struct {
		name    string
		hp, cap int
		danger  string
		width   int
		want    []p
	}{
		{"safe wait", 100, 1, "", 2, nil},
		{"survive by one HP", 51, 0, "ball", 2, []p{hatch}},
		{"lethal at fifty", 50, 0, "ball", 2, nil},
		{"cap permits escape", 25, 1, "hatch", 2, []p{hatch}},
		{"fragile escape through hatch", 25, 0, "hatch", 3, []p{hatch, far}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := game.World{Snapshot: game.Snapshot{TurnNo: 25, Size: &[2]int{tc.width, 1}, Mice: []game.Mouse{{ID: "a", Position: start, HP: tc.hp, Speed: 2, Equipment: game.Equipment{Cap: tc.cap}}}}, Grid: game.Grid{start: {Kind: game.Floor}, hatch: {Kind: game.Floor}, far: {Kind: game.Floor}}, TrapsKnown: map[p]game.Trap{hatch: {Type: "hatch", ActiveAgainTurn: 26}}}
			switch tc.danger {
			case "ball":
				w.BallDangerHard = map[p]int{start: 1}
			case "hatch":
				w.TrapsKnown[start] = w.TrapsKnown[hatch]
			}
			d, _ := validate(&w, game.MouseAction{ID: "a", Path: []p{hatch}})
			var got []p
			if len(d.Mice) > 0 {
				got = d.Mice[0].Path
			}
			if !slices.Equal(got, tc.want) {
				t.Fatal(got, tc.want)
			}
		})
	}
}
