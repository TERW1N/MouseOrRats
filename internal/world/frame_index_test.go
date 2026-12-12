package world

import (
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
)

// Exercise a full history buffer (18565 T292) and the following growth.
func TestSpawnRefusalsStayWithFrameAcrossGrowth(t *testing.T) {
	var tr Tracker
	cfg := game.DefaultConfig()
	s := game.Snapshot{RoundID: "frame", TurnNo: 1, Size: &[2]int{823, 823}}
	tr.Update(s, time.Unix(1, 0), time.Time{}, cfg)
	tr.arenaTimes = make([]arenaTime, 1, 292)
	tr.arenaTimes[0] = arenaTime{turn: 1, at: time.Unix(1, 0)}
	for turn := 2; turn <= 294; turn++ {
		s.TurnNo, s.Moves = turn, nil
		if turn == 292 || turn == 293 {
			s.Moves = []game.MoveResult{{MouseID: "a", Reason: "spawn"}, {MouseID: "b", Reason: "wall"}, {MouseID: "c", Reason: "spawn"}}
		}
		tr.Update(s, time.Unix(int64(turn), 0), time.Time{}, cfg)
	}
	if len(tr.arenaTimes) != 294 {
		t.Fatal(len(tr.arenaTimes))
	}
	for i, frame := range tr.arenaTimes {
		var want []string
		if i == 291 || i == 292 {
			want = []string{"a", "c"}
		}
		if frame.turn != i+1 || !slices.Equal(frame.denied, want) {
			t.Fatalf("frame %d turn %d refusals %v, want %v", i, frame.turn, frame.denied, want)
		}
	}
}
