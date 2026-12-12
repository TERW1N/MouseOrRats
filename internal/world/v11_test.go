package world

import (
	"encoding/json"
	"fmt"
	"testing"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func TestNativeArenaSizeAndBagCap(t *testing.T) {
	for _, n := range []int{911, 601} {
		raw := []byte(fmt.Sprintf(`{"roundId":"native","turnNo":1,"size":[%d,%d],"bags":[{"position":[3,2],"cap":1}]}`, n, n))
		var s api.ArenaResp
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if keys, err := api.UnknownKeys(raw, s); err != nil || keys == nil || len(keys) != 0 {
			t.Fatal(keys, err)
		}
		var tr Tracker
		frame(&tr, s)
		w := &tr.World
		if w.Estimate != (game.Estimate{Valid: true, Center: point{n / 2, n / 2}, Method: "arena size", Radius: float64(n / 2)}) || w.Loot[point{3, 2}].Cap != 1 {
			t.Fatal(w.Estimate, w.Loot)
		}
		s.Size = nil
		s.TurnNo++
		frame(&tr, s)
		if w.MapSize() != [2]int{n, n} {
			t.Fatal("omitted size lost the known bounds")
		}
		tr.confirmLogged(point{n/2 - 1, n / 2})
		s.TurnNo++
		frame(&tr, s)
		if w.Estimate.Method != "confirmed exit" || w.Estimate.Center != (point{n/2 - 1, n / 2}) {
			t.Fatal(w.Estimate)
		}
		frame(&tr, game.Snapshot{RoundID: "next", Size: &[2]int{80, 37}})
		if len(w.Confirmed) != 0 || w.Estimate.Center != (point{40, 18}) || w.Estimate.Radius != 18 {
			t.Fatal(w.Confirmed, w.Estimate)
		}
	}
}

func TestPenaltyAndSpawnLogAttribution(t *testing.T) {
	tr := Tracker{tripScores: []tripScore{{points: 280, losses: 5}}, tripTurns: 10}
	tr.World.Expedition.Completed = 1
	tr.updateScore()
	if got := tr.World.Expedition.Score; got != 273 {
		t.Fatalf("280 minus penalty = %d", got)
	}
	for _, msg := range []string{"mouse a cannot enter respawn room", "mouse b blocked by spawn", "mouse c killed by enemy; path previously blocked by spawn"} {
		tr.countLogEvent(msg)
	}
	if tr.LossEvents.Spawn != 0 {
		t.Fatal(tr.LossEvents)
	}
	tr.countLogEvent("mouse a died from overstaying in the spawn")
	tr.countLogEvent("mouse b died in spawn")
	if tr.LossEvents.Spawn != 2 {
		t.Fatal(tr.LossEvents)
	}
}

func ballAt(x, y int, dir game.Dir, active bool) game.VisibleTrap {
	return game.VisibleTrap{Type: "ball", Position: point{x, y}, Facing: dir, Active: active}
}
func corridor(lo, hi, y int) []point {
	var cells []point
	for x := lo; x <= hi; x++ {
		cells = append(cells, point{x, y})
	}
	return cells
}
func TestBallTrackInKnownCorridorAndSkippedFrames(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 10, Cells: corridor(-5, 200, 0), Traps: []game.VisibleTrap{ballAt(0, 0, game.Right, true)}}
	frame(&tr, s)
	s.TurnNo++
	s.Cells, s.Traps = nil, nil
	frame(&tr, s)
	w := &tr.World
	if len(w.TrackedBalls) != 1 || w.TrackedBalls[0].Position != (point{6, 0}) || w.TrackedBalls[0].LastSeenTurn != 10 || len(w.BallDangerHard) != 0 || len(w.BallDangerSoft) != 7 {
		t.Fatal(w.TrackedBalls, w.BallDangerHard, w.BallDangerSoft)
	}
	for x := 6; x <= 12; x++ {
		if !w.BallDangerSoft[point{x, 0}] {
			t.Fatal(x)
		}
	}
	s.TurnNo += 3
	frame(&tr, s)
	if w.TrackedBalls[0].Position != (point{24, 0}) || w.TrackedBalls[0].TTL != 28 {
		t.Fatal(w.TrackedBalls)
	}
	s.TurnNo = 41
	frame(&tr, s)
	if len(w.TrackedBalls) != 1 || w.TrackedBalls[0].TTL != 1 || !w.BallDangerSoft[point{192, 0}] {
		t.Fatal("missing last known patrol turn", w.TrackedBalls)
	}
	s.TurnNo = 42
	frame(&tr, s)
	if len(w.TrackedBalls)+len(w.BallDangerSoft) != 0 {
		t.Fatal("unobserved floor track outlived its TTL")
	}
}

func TestBallFogBounceOneToOneAndExpiry(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Cells: append(corridor(-20, 2, 0), corridor(-20, 2, 1)...),
		Traps: []game.VisibleTrap{ballAt(0, 0, game.Right, true), ballAt(0, 1, game.Right, true)}}
	frame(&tr, s)
	w := &tr.World
	if w.BallDangerHard[point{2, 0}] != 1 || w.BallDangerHard[point{3, 0}] != 0 || !w.BallDangerSoft[point{6, 0}] || !w.BallDangerSoft[point{-2, 0}] {
		t.Fatal(w.BallDangerHard, w.BallDangerSoft)
	}
	s.TurnNo++
	s.Traps, s.Cells = nil, nil
	frame(&tr, s)
	if len(w.TrackedBalls) != 2 {
		t.Fatal(w.TrackedBalls)
	}
	for y, b := range w.TrackedBalls {
		if b.Position != (point{6, y}) || b.AltPos != (point{-2, y}) || b.AltFacing != game.Left || b.TTL != 2 || b.AltTTL != 2 || !w.BallDangerSoft[point{-8, y}] {
			t.Fatal(b, w.BallDangerSoft)
		}
	}
	s.TurnNo++
	// Input order is reversed. Both visible balls are close to both alternatives.
	s.Traps = []game.VisibleTrap{ballAt(-8, 1, game.Left, true), ballAt(-8, 0, game.Left, true)}
	frame(&tr, s)
	if len(w.TrackedBalls) != 2 {
		t.Fatal("duplicate track after a hidden bounce", w.TrackedBalls)
	}
	for y, b := range w.TrackedBalls {
		if b.Position != (point{-8, y}) || b.AltTTL != 0 || b.LastSeenTurn != 3 || b.TTL != 32 {
			t.Fatal(b)
		}
	}

	frame(&tr, game.Snapshot{RoundID: "fog", TurnNo: 1, Traps: []game.VisibleTrap{ballAt(0, 0, game.Right, true)}})
	for turn := 2; turn <= 4; turn++ {
		frame(&tr, game.Snapshot{RoundID: "fog", TurnNo: turn})
		if turn < 4 {
			if len(w.TrackedBalls) != 1 || w.TrackedBalls[0].TTL != 4-turn {
				t.Fatal(turn, w.TrackedBalls)
			}
		} else if len(w.TrackedBalls)+len(w.BallDangerSoft) != 0 {
			t.Fatal("fog extended TTL", w.TrackedBalls)
		}
	}
}
func TestMissingAndInactiveBall(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Cells: corridor(-10, 20, 0), Traps: []game.VisibleTrap{ballAt(0, 0, game.Right, true)}}
	frame(&tr, s)
	s.TurnNo++
	s.Traps = nil
	s.Cells = []point{{6, 0}}
	frame(&tr, s)
	w := &tr.World
	if len(w.TrackedBalls)+len(w.BallDangerSoft) != 0 {
		t.Fatal("visible empty prediction retained", w.TrackedBalls)
	}
	s.Traps = []game.VisibleTrap{ballAt(0, 0, game.Right, false)}
	for turn := 3; turn <= 6; turn++ {
		s.TurnNo = turn
		frame(&tr, s)
		if len(w.TrackedBalls) != 1 || len(w.BallDangerHard) != 1 || w.BallDangerHard[point{0, 0}] != 1 || !w.BallDangerSoft[point{6, 0}] {
			t.Fatal(turn, w.TrackedBalls)
		}
	}
	s.TurnNo++
	s.Traps, s.Cells = nil, nil
	frame(&tr, s)
	if len(w.BallDangerHard) != 0 || !w.BallDangerSoft[point{0, 0}] || !w.BallDangerSoft[point{6, 0}] {
		t.Fatal("disarmed ball lost outside view", w.BallDangerSoft)
	}
}
func TestHardCountsPassagesOfDistinctBallsAfterBounce(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Cells: corridor(1, 2, 0), Walls: []point{{0, 0}, {3, 0}},
		Traps: []game.VisibleTrap{ballAt(1, 0, game.Right, true), ballAt(2, 0, game.Left, true)}}
	frame(&tr, s)
	if len(tr.World.BallDangerHard) != 2 || tr.World.BallDangerHard[point{1, 0}] != 7 || tr.World.BallDangerHard[point{2, 0}] != 7 {
		t.Fatal(tr.World.BallDangerHard)
	}
}
