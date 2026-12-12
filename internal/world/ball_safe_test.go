package world

import (
	"datsescape/internal/game"
	"reflect"
	"testing"
	"time"
)

func TestObservedBallTrapFreeOnlyKnownSweep(t *testing.T) {
	type pt = game.Point
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Size: &[2]int{50, 50},
		Traps: []game.VisibleTrap{{Type: "ball", Position: pt{10, 10}, Facing: game.Right, Active: true}, {Type: "ball", Position: pt{20, 15}, Facing: game.Dir("bad"), Active: true}},
		Walls: []pt{{13, 10}}, Cells: []pt{{20, 15}, {10, 10}, {11, 10}, {12, 10}, {9, 10}, {7, 10}, {6, 10}}}
	var a, b Tracker
	cfg := game.DefaultConfig()
	tick := func() {
		t.Helper()
		now := time.Unix(int64(s.TurnNo), 0)
		cfg.EnableBallPathSafe = false
		a.Update(s, now, time.Time{}, cfg)
		cfg.EnableBallPathSafe = true
		b.Update(s, now, time.Time{}, cfg)
		x, y := &a.World, &b.World
		if len(x.BallTrapFree) != 0 || !reflect.DeepEqual(x.BallDangerHard, y.BallDangerHard) || !reflect.DeepEqual(x.BallDangerSoft, y.BallDangerSoft) || !reflect.DeepEqual(x.OwnSafe, y.OwnSafe) || !reflect.DeepEqual(x.TrackedBalls, y.TrackedBalls) {
			t.Fatal("changed hazard projection")
		}
	}
	tick()
	want := map[pt]bool{{10, 10}: true, {11, 10}: true, {12, 10}: true, {9, 10}: true}
	if !reflect.DeepEqual(b.World.BallTrapFree, want) {
		t.Fatal(b.World.BallTrapFree)
	}
	s.TurnNo = 3
	s.Traps = nil
	s.Cells = []pt{{8, 10}, {5, 10}}
	tick()
	if !reflect.DeepEqual(b.World.BallTrapFree, want) {
		t.Fatal("invisible or alt sweep", b.World.BallTrapFree)
	}
	rememberTrap(&b.World, pt{11, 10}, "hatch", 3)
	rememberTrap(&b.World, pt{10, 10}, "teleport", 3)
	if b.World.BallTrapFree[pt{11, 10}] || b.World.BallTrapFree[pt{10, 10}] {
		t.Fatal("late log did not revoke mark")
	}
	s.TurnNo = 5
	s.Traps = []game.VisibleTrap{{Type: "ball", Position: pt{10, 10}, Facing: game.Right, Active: true}}
	tick()
	if b.World.BallTrapFree[pt{11, 10}] || b.World.BallTrapFree[pt{10, 10}] || !b.World.BallTrapFree[pt{8, 10}] {
		t.Fatal("rearmed or missing known floor", b.World.BallTrapFree)
	}
	s.RoundID = "next"
	s.Traps = nil
	tick()
	if len(b.World.BallTrapFree) != 0 {
		t.Fatal("marks crossed rounds")
	}
}

func TestBallTrapFreeNoInterpolationOrAlt(t *testing.T) {
	type pt = game.Point
	cfg := game.DefaultConfig()
	cfg.EnableBallPathSafe = true
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Size: &[2]int{50, 50}, Traps: []game.VisibleTrap{{Type: "ball", Position: pt{10, 10}, Facing: game.Right, Active: true}}}
	for x := 4; x <= 25; x++ {
		if x != 12 {
			s.Cells = append(s.Cells, pt{x, 10})
		}
	}
	tr.Update(s, time.Unix(1, 0), time.Time{}, cfg)
	if len(tr.World.BallTrapFree) != 2 || !tr.World.BallTrapFree[pt{11, 10}] {
		t.Fatal(tr.World.BallTrapFree)
	}
	s.TurnNo = 2
	s.Cells = append(s.Cells, pt{12, 10})
	s.Traps[0].Position = pt{17, 10}
	tr.Update(s, time.Unix(2, 0), time.Time{}, cfg)
	for x := 12; x < 17; x++ {
		if tr.World.BallTrapFree[pt{x, 10}] {
			t.Fatal("interpolated", x)
		}
	}
}
