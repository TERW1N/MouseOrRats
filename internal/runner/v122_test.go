package runner

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

type acceptedPlanner struct {
	t        *testing.T
	accepted bool
}

func (p acceptedPlanner) Decide(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
	if w.TurnNo == 128 {
		cmd := w.LastAccepted
		if p.accepted {
			if cmd.RoundID != w.RoundID || cmd.TurnNo != 127 || len(cmd.Mice) != 1 || !slices.Equal(cmd.Mice[0].Path, []game.Point{{1, 0}, {2, 0}}) {
				p.t.Fatal("sanitized acceptance lost", cmd)
			}
		} else if len(cmd.Mice) > 0 {
			p.t.Fatal("rejected POST recorded", cmd)
		}
	}
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{{ID: "moving", Path: []game.Point{{1, 0}, {2, 0}, {3, 0}}}}}}
}

func TestPostOutcomeSuppliesCollisionEvidence(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		s := game.Snapshot{RoundID: "r", TurnNo: 127, NextTurnIn: .25, Mice: []game.Mouse{{ID: "moving", HP: 100, Speed: 3}, {ID: "stationary", HP: 100, Position: game.Point{3, 0}}}}
		next := s
		next.TurnNo++
		next.Moves = []game.MoveResult{{MouseID: "moving", Reason: "collision"}}
		f := &fixtureAPI{t: t, cancel: cancel, stopAfter: 2, failFirst: !accepted, arenas: []game.Snapshot{s, next}}
		r := Runner{API: f, Planner: acceptedPlanner{t, accepted}, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
		err := r.Run(ctx)
		cancel()
		if !errors.Is(err, context.Canceled) || f.posts != 2 {
			t.Fatal(err, f.sequence)
		}
	}
}

func TestExpiredMoveNotSentAndShortTurnSkipsPostLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := game.Snapshot{RoundID: "r", TurnNo: 127, NextTurnIn: .020, Mice: []game.Mouse{{ID: "a", HP: 100}}, Moves: []game.MoveResult{{Reason: "invalid"}}}
	second, third := s, s
	second.TurnNo, second.NextTurnIn = 128, .095
	third.TurnNo, third.NextTurnIn = 129, .35
	f := &fixtureAPI{t: t, cancel: cancel, stopAfter: 2, arenas: []game.Snapshot{s, second, third}}
	r := Runner{API: f, Planner: &deadlinePlanner{t: t}, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
	err := r.Run(ctx)
	if !errors.Is(err, context.Canceled) || !slices.Equal(f.sequence, []string{"rounds", "arena", "arena", "move", "arena", "move"}) {
		t.Fatal(err, f.sequence)
	}
}
