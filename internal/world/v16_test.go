package world

import (
	"testing"

	"datsescape/internal/game"
)

func Test18559T396To402LastPatrolTurn(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "18559", TurnNo: 369, Cells: corridor(775, 784, 412), Walls: []point{{774, 412}, {785, 412}}, Traps: []game.VisibleTrap{ballAt(781, 412, game.Right, true)}}
	frame(&tr, s)
	s.TurnNo = 370
	s.Traps[0].Facing = game.Left
	frame(&tr, s)
	s.Traps, s.Cells = nil, nil
	for _, turn := range []int{395, 396, 401, 402} {
		s.TurnNo = turn
		frame(&tr, s)
		w := &tr.World
		if got := w.BallDangerSoft[point{779, 412}]; got != (turn == 395 || turn == 401) || len(w.BallDangerHard) != 0 {
			t.Fatal(turn, w.TrackedBalls, w.BallDangerSoft)
		}
	}
}

func Test18558T299To303EnemyTeleport(t *testing.T) {
	var tr Tracker
	q := point{43, 398}
	e := game.EnemyMouse{Mouse: mouse("enemy", q, 4), Walked: []point{{44, 396}, {43, 396}, {43, 397}, q}}
	s := game.Snapshot{RoundID: "18558", TurnNo: 298, Enemy: []game.EnemyMouse{e}}
	frame(&tr, s)
	w := &tr.World
	if !w.EnemySafe[q] {
		t.Fatal("missing initial trail")
	}
	s.Enemy[0].Position = point{40, 400}
	for turn := 299; turn <= 304; turn++ {
		s.TurnNo = turn
		frame(&tr, s)
		if w.CautionAt(q) != (turn <= 303) || w.EnemySafe[q] != (turn == 304) || w.CautionAt(point{40, 400}) || len(w.TrapsKnown) != 0 {
			t.Fatal(turn, w.TempTrapCaution, w.EnemySafe)
		}
		s.Enemy[0].Position = q
	}
}
