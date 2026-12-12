package world

import (
	"testing"

	"datsescape/internal/game"
)

func TestDashMarkerIsNotTravel(t *testing.T) {
	for _, n := range []int{1, 3} {
		var tr Tracker
		m := mouse("m", point{10, 10}, 2)
		s := game.Snapshot{RoundID: "dash", TurnNo: 10, Mice: []game.Mouse{m}}
		frame(&tr, s)
		path := []point{{11, 10}, {12, 10}, {13, 10}}[:n]
		tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: s.TurnNo, Mice: []game.MouseAction{{ID: m.ID, Target: "enemy", Path: path}}})
		pos := m.Position
		if n > 1 {
			pos = path[n-2]
		}
		s.TurnNo++
		s.Mice[0].Position = pos
		s.Moves = []game.MoveResult{{MouseID: m.ID, Action: "dash", Requested: n, Steps: n - 1, Position: &pos, Completed: true}}
		frame(&tr, s)
		if a := tr.World.LastAccepted.Mice[0]; a.Target != "enemy" || len(a.Path) != n || a.Path[n-1] != path[n-1] {
			t.Fatal("changed wire command", a)
		}
		for i, q := range path {
			if tr.World.OwnSafe[q] != (i < n-1) {
				t.Fatal("incorrect evidence", tr.World.OwnSafe)
			}
		}
		if _, ok := tr.blockedSteps[mouseTurn{m.ID, 10}]; ok {
			t.Fatal("marker recorded as an obstacle")
		}
	}
}

func TestDisappearingDashBanksAtStop(t *testing.T) {
	var tr Tracker
	m := mouse("m", point{10, 10}, 4)
	stop, marker := point{11, 10}, point{12, 10}
	s := game.Snapshot{RoundID: "dash", TurnNo: 10, Mice: []game.Mouse{m}, EvacuationCells: []point{stop}}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: s.TurnNo, Mice: []game.MouseAction{{ID: m.ID, Target: "enemy", Path: []point{stop, marker}}}})
	s.TurnNo++
	s.Mice = nil
	frame(&tr, s)
	if tr.CoinsDelivered != 4 || tr.PendingDisappearances() != 0 {
		t.Fatal(tr.CoinsDelivered, tr.pending)
	}
}
