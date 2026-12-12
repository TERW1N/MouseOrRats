package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/strategy"
)

func TestNativeExitOnRepeatedArenaInRunAndReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := game.Snapshot{RoundID: "repeat", TurnNo: 1, NextTurnIn: .23, Size: &[2]int{11, 11}}
	late, next := s, s
	late.EvacuationCells, next.TurnNo = []game.Point{{3, 4}}, 2
	f := &fixtureAPI{t: t, cancel: cancel, stopOnExhaustion: true, arenas: []game.Snapshot{s, late, next}}
	dir := t.TempDir()
	next.Moves = []game.MoveResult{{Reason: "invalid"}}
	f.arenas[2] = next
	var live, replay bytes.Buffer
	r := Runner{API: f, BaseURL: "https://fixture.invalid", Planner: new(strategy.Planner),
		Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(dir), Out: &live, Log: log.New(io.Discard, "", 0)}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) || f.posts != 0 || f.arenasRead != 3 {
		t.Fatal(err, f.sequence)
	}
	known, err := readKnownExit(filepath.Join(dir, "known_exit.json"))
	if err != nil || !slices.Equal(known.ConfirmedCells, late.EvacuationCells) {
		t.Fatal(known, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"kind":"move"`)) || bytes.Count(data, []byte(`"kind":"tick_summary"`)) != 2 || !slices.Contains(f.sequence, "logs") || r.postCount != 0 {
		t.Fatal("empty-turn POST, telemetry or log polling", f.sequence)
	}
	if err := Replay(context.Background(), bytes.NewReader(data), &replay, new(strategy.Planner), r.Config.Value); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{live.String(), replay.String()} {
		if strings.Count(out, "reasonErrors=") != 2 || !strings.Contains(out, "[2] mice=0 coins=0 knownCells=1 exit=confirmed[3 4]") {
			t.Fatal(out)
		}
	}
}

type earlyAPI struct {
	fixtureAPI
	delay           time.Duration
	before, timeout bool
}

func (f *earlyAPI) PreMoveLogDelay() time.Duration { return f.delay }
func (f *earlyAPI) GetLogs(ctx context.Context) ([]api.LogMessage, api.RawHTTP, error) {
	f.sequence = append(f.sequence, "logs")
	if f.before {
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > 250*time.Millisecond {
			f.t.Fatal("missing short deadline")
		}
	} else {
		f.cancel()
	}
	if f.timeout {
		<-ctx.Done()
		return nil, raw(0, nil), ctx.Err()
	}
	v := []api.LogMessage{{Message: "mouse a fell into a hatch at [4 2]"}}
	return v, raw(200, v), nil
}

type logPlanner struct{ f *earlyAPI }

func (p logPlanner) Decide(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
	p.f.sequence = append(p.f.sequence, "decide")
	if _, ok := w.TrapsKnown[game.Point{4, 2}]; ok != (p.f.before && !p.f.timeout) {
		p.f.t.Fatal("incorrect world at decision", w.TrapsKnown)
	}
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo}}
}

func TestLogsBeforeDecisionOrAfterMoveOnce(t *testing.T) {
	for _, tc := range []struct {
		name            string
		seconds         float64
		delay           time.Duration
		before, timeout bool
	}{
		{"before", 1.7, 0, true, false}, {"timeout still posts once", 1.7, 0, true, true},
		{"planner and RTT reserve", .55, 0, false, false}, {"POST quota first", 1.43, time.Second, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			f := &earlyAPI{fixtureAPI: fixtureAPI{t: t, cancel: cancel, arenas: []game.Snapshot{{RoundID: "r", TurnNo: 8, Mice: []game.Mouse{{ID: "a", HP: 100}}, NextTurnIn: tc.seconds, Moves: []game.MoveResult{{MouseID: "a", Reason: "trap"}}}}}, delay: tc.delay, before: tc.before, timeout: tc.timeout}
			want := []string{"rounds", "arena", "decide", "move", "logs"}
			if tc.before {
				f.stopAfter = 1
				want = []string{"rounds", "arena", "logs", "decide", "move"}
			}
			r := Runner{API: f, Planner: logPlanner{f}, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
			if err := r.Run(ctx); !errors.Is(err, context.Canceled) || !slices.Equal(f.sequence, want) {
				t.Fatal(err, f.sequence)
			}
		})
	}
}

func TestEarlyLogsForDamageLossAndTeleport(t *testing.T) {
	m := game.Mouse{ID: "m", HP: 100}
	prev := game.Snapshot{RoundID: "r", Mice: []game.Mouse{m}}
	for _, v := range []struct {
		s    game.Snapshot
		want bool
	}{
		{prev, false}, {game.Snapshot{RoundID: "new"}, false}, {game.Snapshot{RoundID: "r"}, true},
		{game.Snapshot{RoundID: "r", Mice: prev.Mice, TrapEvents: []game.TrapEvent{{Type: "teleport"}}}, true},
		{game.Snapshot{RoundID: "r", Mice: []game.Mouse{{ID: "m", HP: 99}}}, true},
		{game.Snapshot{RoundID: "r", Mice: prev.Mice, Moves: []game.MoveResult{{Reason: "teleport"}}}, true},
	} {
		if game.EarlyLogs(prev, v.s) != v.want {
			t.Fatal(v)
		}
	}
}
