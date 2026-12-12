package runner

import (
	"bytes"
	"context"
	"encoding/json"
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
	"datsescape/internal/world"
)

type fixtureAPI struct {
	t                 *testing.T
	sequence          []string
	arenas            []game.Snapshot
	posts, arenasRead int
	stopAfter         int
	stopOnExhaustion  bool
	failFirst         bool
	cancel            context.CancelFunc
}

func raw(status int, body any) api.RawHTTP {
	b, _ := json.Marshal(body)
	return api.RawHTTP{TS: time.Now().Add(-time.Millisecond), Latency: time.Millisecond, Status: status, RawResp: b}
}
func (f *fixtureAPI) GetRounds(context.Context) (api.RoundsResp, api.RawHTTP, error) {
	f.sequence = append(f.sequence, "rounds")
	start := time.Now().Add(-time.Minute)
	r := api.RoundsResp{Now: time.Now(), Rounds: []api.Round{{Name: "test", Status: "active", StartAt: start, EndAt: start.Add(time.Hour)}}}
	return r, raw(200, r), nil
}
func (f *fixtureAPI) GetArena(context.Context) (api.ArenaResp, api.RawHTTP, error) {
	f.sequence = append(f.sequence, "arena")
	if f.arenasRead >= len(f.arenas) {
		if f.stopOnExhaustion {
			f.cancel()
			return game.Snapshot{}, raw(0, nil), context.Canceled
		}
		f.t.Fatal("unexpected arena poll")
	}
	a := f.arenas[f.arenasRead]
	f.arenasRead++
	return a, raw(200, a), nil
}
func (f *fixtureAPI) PostMoveDelay() time.Duration { return 0 }
func (f *fixtureAPI) PostMove(_ context.Context, cmd api.MoveReq) (api.MoveResp, api.RawHTTP, error) {
	f.sequence = append(f.sequence, "move")
	f.posts++
	status := 200
	var err error
	r := api.MoveResp{}
	if f.failFirst && f.posts == 1 {
		status = 400
		err = errors.New("HTTP 400")
		r.Code = 400
		r.Errors = []string{"stale turn"}
	}
	if f.posts == f.stopAfter {
		f.cancel()
	}
	ex := raw(status, r)
	ex.RawReq, _ = json.Marshal(cmd)
	return r, ex, err
}
func (f *fixtureAPI) GetLogs(context.Context) ([]api.LogMessage, api.RawHTTP, error) {
	f.sequence = append(f.sequence, "logs")
	msg := []api.LogMessage{{Message: "mouse mouse-a evacuated at [2 2]"}}
	return msg, raw(200, msg), nil
}

type deadlinePlanner struct {
	t     *testing.T
	calls int
}

func (p *deadlinePlanner) Decide(ctx context.Context, w *game.World, cfg game.Config) game.TickDecision {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 350*time.Millisecond {
		p.t.Fatal("planner has no 350ms budget")
	}
	p.calls++
	return new(strategy.Planner).Decide(ctx, w, cfg)
}
func TestRunnerStaleRefreshLogsRotationAndReplay(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a := game.Mouse{ID: "mouse-a", Position: game.Point{2, 1}, Speed: 5, HP: 100, Pocket: game.Pocket{Coins: 2}}
	b := game.Mouse{ID: "mouse-b", Position: game.Point{1, 2}, Speed: 5, HP: 100, Pocket: game.Pocket{Coins: 1}}
	s := game.Snapshot{RoundID: "first", Size: &[2]int{5, 5}, TurnNo: 0, NextTurnIn: .23, Mice: []game.Mouse{a, b}, Cells: []game.Point{{2, 1}, {1, 2}, {2, 2}}}
	n := s
	n.TurnNo++
	exit := game.Point{2, 2}
	alive := true
	last := n
	last.TurnNo++
	last.Mice = []game.Mouse{b}
	last.Moves = []game.MoveResult{{MouseID: a.ID, Alive: &alive, Completed: true, Position: &exit}}
	next := s
	next.RoundID = "second"
	next.Mice = []game.Mouse{b}
	api := &fixtureAPI{t: t, cancel: cancel, failFirst: true, stopAfter: 4, arenas: []game.Snapshot{s, s, n, last, next}}
	planner := &deadlinePlanner{t: t}
	var output, diagnostics bytes.Buffer
	cfg := &game.ConfigFile{Path: "../../configs/bot.json"}
	r := Runner{BaseURL: "https://fixture.invalid", API: api, Config: cfg, Planner: planner, Recorder: record.New(dir), Out: &output, Log: log.New(&diagnostics, "", 0)}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	want := []string{"rounds", "arena", "move", "arena", "arena", "move", "arena", "move", "logs", "arena", "move"}
	if !slices.Equal(api.sequence, want) || planner.calls != 4 {
		t.Fatal(api.sequence, planner.calls)
	}
	if strings.Count(output.String(), "reasonErrors=") != 4 || !strings.Contains(diagnostics.String(), "HTTP 400") {
		t.Fatal(output.String(), diagnostics.String())
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 2 {
		t.Fatal(files)
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		confirmed, rounds := 0, 0
		err = record.Read(bytes.NewReader(data), func(e record.Entry) error {
			if e.Kind == "rounds" {
				rounds++
			}
			if e.Kind == "tick_summary" && len(e.Debug.Confirmed) > 0 {
				if e.Debug.Confirmed[0] != exit {
					t.Fatal(e.Debug)
				}
				if e.RoundID == "first" && e.Debug.Expedition.Score != 31 ||
					e.RoundID == "second" && (e.Debug.Expedition.Score != 0 || e.Debug.Estimate.Method != "arena size") {
					t.Fatal(e.Debug)
				}
				confirmed++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var replay bytes.Buffer
		if err := Replay(context.Background(), bytes.NewReader(data), &replay, new(strategy.Planner), cfg.Value); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(filepath.Base(path), "first_") {
			if confirmed != 1 || rounds != 1 || strings.Count(replay.String(), "reasonErrors=") != 3 {
				t.Fatal(confirmed, rounds, replay.String())
			}
		} else if confirmed != 0 || strings.Count(replay.String(), "reasonErrors=") != 1 || strings.Contains(replay.String(), "exit=confirmed") {
			t.Fatal("second round inherited its predecessor’s exit", replay.String())
		}
	}
	known, err := readKnownExit(filepath.Join(dir, "known_exit.json"))
	if err != nil || !slices.Equal(known.ConfirmedCells, []game.Point{exit}) {
		t.Fatal(known, err)
	}
	// A fresh runner may restore the same round and dimensions.
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	next.RoundID = "first"
	r.API = &fixtureAPI{t: t, cancel: stop, stopAfter: 1, arenas: []game.Snapshot{next}}
	r.Recorder = record.New(dir)
	output.Reset()
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(output.String(), "exit=confirmed[2 2]") {
		t.Fatal(err, output.String())
	}
}

func TestMoveLogsTriggers(t *testing.T) {
	for _, reason := range []string{"trap", "teleport", "invalid"} {
		if !moveNeedsLogs(game.MoveResult{Reason: reason, Completed: true}) {
			t.Fatalf("missed explicit %q", reason)
		}
	}
	for _, reason := range []string{"wall", "border", "spawn", "collision"} {
		if moveNeedsLogs(game.MoveResult{Reason: reason, Steps: 1, Requested: 2}) {
			t.Fatalf("explained stop %q", reason)
		}
	}
	if !moveNeedsLogs(game.MoveResult{Steps: 1, Requested: 3}) || !moveNeedsLogs(game.MoveResult{Reason: "unexpected", Requested: 1}) ||
		moveNeedsLogs(game.MoveResult{Steps: 3, Requested: 3}) || moveNeedsLogs(game.MoveResult{Completed: true, Requested: 1}) {
		t.Fatal("unexplained interruptions")
	}
}
func TestScheduleUsesServerClockAndNextStart(t *testing.T) {
	local := time.Unix(1000000, 0)
	server := local.Add(time.Hour)
	r := api.RoundsResp{Now: server, Rounds: []api.Round{{Status: "finished", StartAt: server.Add(-time.Hour)}, {Status: "upcoming", StartAt: server.Add(2 * time.Second)}}}
	s := scheduleFrom(r, local)
	if s.active || s.offset != time.Hour || s.wait != 2*time.Second {
		t.Fatal(s)
	}
	r.Rounds[1].StartAt = server.Add(time.Hour)
	if s = scheduleFrom(r, local); s.wait < 5*time.Second || s.wait > 10*time.Second {
		t.Fatal(s)
	}
	r.Rounds[1].Status = "active"
	r.Rounds[1].EndAt = server.Add(20 * time.Minute)
	if s = scheduleFrom(r, local); !s.active || s.end != r.Rounds[1].EndAt {
		t.Fatal(s)
	}
}
func TestReplayRejectsCorruptInput(t *testing.T) {
	if err := Replay(context.Background(), strings.NewReader("{"), io.Discard, new(strategy.Planner), game.DefaultConfig()); err == nil {
		t.Fatal("missing diagnostic")
	}
}

func TestKnownExitRequiresMatchingNativeSize(t *testing.T) {
	const base = "https://test.invalid"
	cells := []game.Point{{99, 100}, {101, 100}}
	for _, tc := range []struct {
		name, contents string
		size           *[2]int
		trusted        bool
	}{
		{"same round and size", `{"roundId":"round","baseURL":"https://test.invalid/","mapSize":[601,601],"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, true},
		{"other round", `{"roundId":"prev","baseURL":"https://test.invalid","mapSize":[601,601],"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, false},
		{"missing round", `{"baseURL":"https://test.invalid","mapSize":[601,601],"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, false},
		{"other size", `{"roundId":"round","baseURL":"https://test.invalid","mapSize":[911,911],"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, false},
		{"other server", `{"roundId":"round","baseURL":"https://prod.invalid","mapSize":[601,601],"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, false},
		{"legacy array", `[[99,100],[101,100]]`, &[2]int{601, 601}, false},
		{"legacy scale", `{"baseURL":"https://test.invalid","mapScaleHint":442,"confirmedCells":[[99,100],[101,100]]}`, &[2]int{601, 601}, false},
		{"unknown current size", `{"roundId":"round","baseURL":"https://test.invalid","mapSize":[601,601],"confirmedCells":[[99,100],[101,100]]}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "known_exit.json")
			if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
				t.Fatal(err)
			}
			k, err := readKnownExit(path)
			if err != nil {
				t.Fatal(err)
			}
			var tr world.Tracker
			s := game.Snapshot{RoundID: "round", TurnNo: 1, Size: tc.size}
			k.seed(&tr, base, s)
			tr.Update(s, time.Now(), time.Time{}, game.DefaultConfig())
			if got := slices.Equal(tr.World.Confirmed, cells); got != tc.trusted || tr.ExitHint != nil {
				t.Fatal(tr.World.Confirmed, tr.ExitHint)
			}
			if tc.size != nil && (tr.World.Estimate.Method != "arena size" || tr.World.Estimate.Center != (game.Point{300, 300})) {
				t.Fatal(tr.World.Estimate)
			}
		})
	}
	path := filepath.Join(t.TempDir(), "known_exit.json")
	k := knownExit{BaseURL: base, MapSize: [2]int{911, 911}, MapScaleHint: 442, ConfirmedCells: cells}
	if err := writeKnownExit(path, k); err != nil {
		t.Fatal(err)
	}
	read, err := readKnownExit(path)
	if err != nil || !k.equal(read) {
		t.Fatal(read, err)
	}
	if err := os.WriteFile(path, []byte(`[[0,0],[10,1]]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readKnownExit(path); err == nil {
		t.Fatal("exit exceeds 5x5")
	}
}

func TestLiveSummaryFailureDoesNotStopRunner(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "live_summary.json"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	f := &fixtureAPI{t: t, cancel: cancel, stopOnExhaustion: true, arenas: []game.Snapshot{
		{RoundID: "first", TurnNo: 5, NextTurnIn: .23}, {RoundID: "first", TurnNo: 6, NextTurnIn: .23}, {RoundID: "next", TurnNo: 1, NextTurnIn: .23},
	}}
	var warnings bytes.Buffer
	r := Runner{API: f, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Planner: new(strategy.Planner), Recorder: record.New(dir), Out: io.Discard, Log: log.New(&warnings, "", 0)}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) || f.posts != 0 || f.arenasRead != 3 || !strings.Contains(warnings.String(), "live_summary.json warning") {
		t.Fatal(err, f.posts, warnings.String())
	}
}
