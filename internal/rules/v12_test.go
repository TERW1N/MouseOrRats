package rules

import (
	"datsescape/internal/game"
	"testing"
)

func TestBallPassesAndParkingAcrossCommand(t *testing.T) {
	m := game.Mouse{ID: "m", HP: 100, Speed: 5, Equipment: game.Equipment{Cap: 1}}
	w := game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{m}},
		BallPasses:     map[p][]int{{1, 0}: {1}, {2, 0}: {1}, {3, 0}: {2}},
		BallDangerHard: map[p]int{{1, 0}: 1, {2, 0}: 1, {3, 0}: 1}}
	path := []p{{1, 0}, {2, 0}, {3, 0}}
	a, why := validate(&w, game.MouseAction{ID: "m", Path: path})
	if len(why) == 0 || len(a.Mice) != 1 || len(a.Mice[0].Path) != 2 {
		t.Fatal("one cap across two legs", a, why)
	}
	w.BallDangerHard = map[p]int{{1, 0}: 1}
	w.BallPasses = nil
	w.BallParking = map[p]int{{1, 0}: 1}
	w.Mice[0].Equipment.Cap = 0
	if a, why = validate(&w, game.MouseAction{ID: "m", Path: path}); len(why) != 0 || len(a.Mice[0].Path) != 3 {
		t.Fatal("inactive ball in transit", a, why)
	}
	if a, why = validate(&w, game.MouseAction{ID: "m", Path: path[:1]}); len(why) == 0 || len(a.Mice) != 0 {
		t.Fatal("parked on inactive ball", a, why)
	}
}
func TestRecallRequiresAtMostTwoLive(t *testing.T) {
	w := game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 2, Mice: []game.Mouse{{ID: "a", HP: 1}, {ID: "b", HP: 1}, {ID: "c", HP: 1}}}}
	cmd := game.TickDecision{Command: game.Command{RoundID: "r", TurnNo: 2, Recall: true}}
	if d, _ := ValidateAndSanitize(&w, cmd); d.Recall {
		t.Fatal("three recalled")
	}
	w.Mice[2].HP = 0
	if d, _ := ValidateAndSanitize(&w, cmd); !d.Recall {
		t.Fatal("two denied")
	}
}
