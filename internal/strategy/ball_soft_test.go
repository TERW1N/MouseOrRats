package strategy

import (
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func TestWoundedSoftBallPaths(t *testing.T) {
	// Local coordinates. T187 crossed on step one, T720 and T581 on pickup.
	for _, tc := range []struct {
		name                             string
		hp, cap, coins                   int
		sweep, goal                      p
		loot, bank, mustLeave, wantCross bool
	}{
		{"18553 T187 transit", 50, 0, 0, p{2, 1}, p{4, 1}, false, false, false, false},
		{"18553 T720 cheese", 50, 0, 4, p{4, 1}, p{4, 1}, true, false, false, false},
		{"18554 T581 bag", 30, 0, 2, p{4, 1}, p{4, 1}, true, false, false, false},
		{"threshold transit", 75, 0, 1, p{3, 1}, p{4, 1}, true, false, false, false},
		{"healthy", 76, 0, 1, p{3, 1}, p{4, 1}, true, false, false, true},
		{"cap", 30, 1, 1, p{3, 1}, p{4, 1}, true, false, false, true},
		{"immediate bank", 50, 0, 7, p{3, 1}, p{4, 1}, false, true, false, true},
		{"only escape", 50, 0, 1, p{2, 1}, p{4, 1}, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mouse := m("courier", 1, 1, tc.coins)
			mouse.HP, mouse.Equipment.Cap, mouse.Speed = tc.hp, tc.cap, 3
			w := ground(19, 3, mouse)
			w.Size = &[2]int{19, 3}
			for x := 0; x < 19; x++ {
				for _, y := range []int{0, 2} {
					w.SetCell(p{x, y}, game.Cell{Kind: game.Wall})
				}
			}
			w.SetCell(p{0, 1}, game.Cell{Kind: game.Wall})
			w.BallDangerSoft = map[p]bool{tc.sweep: true}
			if tc.mustLeave {
				w.BallDangerHard[mouse.Position] = 1
			}
			if tc.loot {
				w.Loot[tc.goal] = game.Loot{Pocket: game.Pocket{Cheese: 1, Coins: 1}, LastSeenTurn: w.TurnNo}
			}
			if tc.bank {
				w.Confirmed = []p{tc.goal}
				w.SetCell(tc.goal, game.Cell{Kind: game.ExitConfirmed})
			}
			path := plan(t, w, game.DefaultConfig()).Mice[0].Path
			if slices.Contains(path, tc.sweep) != tc.wantCross || tc.bank && !slices.Contains(path, tc.goal) {
				t.Fatalf("path %v", path)
			}
			a := game.MouseAction{ID: mouse.ID, Path: []p{{2, 1}, {3, 1}, tc.goal}}
			clean, _ := rules.ValidateAndSanitize(w, game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{a}}})
			var kept []p
			if len(clean.Mice) > 0 {
				kept = clean.Mice[0].Path
			}
			if slices.Contains(kept, tc.sweep) != tc.wantCross {
				t.Fatalf("sanitized path %v", kept)
			}
		})
	}
}

func TestWoundedSoftBallLootDetour(t *testing.T) {
	mouse := m("courier", 1, 1, 2)
	mouse.HP = 50
	w := ground(30, 3, mouse)
	w.Size = &[2]int{30, 3}
	w.BallDangerSoft = map[p]bool{{3, 1}: true}
	goal := p{4, 1}
	w.Loot[goal] = game.Loot{Pocket: game.Pocket{Cheese: 1}, LastSeenTurn: w.TurnNo}
	path := plan(t, w, game.DefaultConfig()).Mice[0].Path
	if len(path) != 5 || path[4] != goal || slices.Contains(path, p{3, 1}) {
		t.Fatalf("missed safe detour to cheese: %v", path)
	}
}
