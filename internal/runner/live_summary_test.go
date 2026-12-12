package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func readLive(t *testing.T, path string) *liveSummary {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(data) > 2000 {
		t.Fatal("reading live summary", len(data), err)
	}
	var s liveSummary
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

func TestSummarySizeP95AndAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live_summary.json")
	var tr world.Tracker
	tr.Update(game.Snapshot{RoundID: "round", TurnNo: 5}, time.Unix(1, 0), time.Time{}, game.DefaultConfig())
	r := roundTelemetry{unknownKeys: make(map[string]bool)}
	for i := 20; i >= 1; i-- {
		r.observe(record.Entry{HTTPStatus: 200, LatencyMs: float64(i)})
	}
	r.unknownKeys[strings.Repeat("<", 1000)] = true
	for i := range 200 {
		r.unknownKeys[fmt.Sprintf("enemy[].future.%d<>&", i)] = true
	}
	if err := r.write(path, &tr); err != nil {
		t.Fatal(err)
	}
	s := readLive(t, path)
	if s == nil || s.RTTP95Ms != 19 || s.MinDistToCenter != nil || s.BestMousePos != nil ||
		len(s.UnknownKeys) == 0 || !slices.IsSorted(s.UnknownKeys) || s.UnknownOverflow == 0 ||
		len(s.UnknownKeys)+s.UnknownOverflow != len(r.unknownKeys) {
		t.Fatal(s)
	}
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	tr.World.TurnNo++
	if err := r.write(path, &tr); err != nil {
		t.Fatal(err)
	}
	var previous liveSummary
	if err := json.NewDecoder(old).Decode(&previous); err != nil || previous.TurnNo != 5 || readLive(t, path).TurnNo != 6 {
		t.Fatal("existing reader did not retain the complete previous file", previous.TurnNo, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("temporary file left behind", files, err)
	}
}

type summaryAPI struct {
	fixtureAPI
	path       string
	beforeMove []*liveSummary
	roundPolls int
	logPolls   int
	inLobby    *liveSummary
	atBoundary *liveSummary
}

func (f *summaryAPI) GetArena(ctx context.Context) (api.ArenaResp, api.RawHTTP, error) {
	a, exchange, err := f.fixtureAPI.GetArena(ctx)
	if a.RoundID == "first" {
		exchange.UnknownKeys = []string{"enemy[].future"}
	}
	return a, exchange, err
}

func (f *summaryAPI) PostMove(ctx context.Context, cmd api.MoveReq) (api.MoveResp, api.RawHTTP, error) {
	f.beforeMove = append(f.beforeMove, readLive(f.t, f.path))
	resp, exchange, err := f.fixtureAPI.PostMove(ctx, cmd)
	if cmd.TurnNo == 4 {
		exchange.Status = 429
		err = errors.New("HTTP 429")
	}
	return resp, exchange, err
}

func (f *summaryAPI) GetLogs(context.Context) ([]api.LogMessage, api.RawHTTP, error) {
	f.logPolls++
	if f.logPolls == 2 {
		return nil, raw(429, api.MoveResp{Code: 429}), errors.New("HTTP 429")
	}
	msgs := []api.LogMessage{{Message: "mouse m hit by rolling ball, damage 75 (HP 25/100)"}}
	if f.logPolls == 3 {
		msgs = append(msgs, api.LogMessage{Message: "mouse m teleported [117 719] -> [111 723]"})
	}
	return msgs, raw(200, msgs), nil
}

func (f *summaryAPI) GetRounds(ctx context.Context) (api.RoundsResp, api.RawHTTP, error) {
	f.roundPolls++
	if f.roundPolls == 1 {
		return f.fixtureAPI.GetRounds(ctx)
	}
	if f.roundPolls == 3 {
		f.inLobby = readLive(f.t, f.path)
		f.cancel()
	}
	now := time.Now()
	r := api.RoundsResp{Now: now, Rounds: []api.Round{{Status: "upcoming", StartAt: now.Add(time.Millisecond)}}}
	return r, raw(200, r), nil
}

type summaryPlanner struct {
	strategy.Planner
	api *summaryAPI
}

func (p *summaryPlanner) Decide(ctx context.Context, w *game.World, c game.Config) game.TickDecision {
	if w.RoundID == "second" {
		p.api.atBoundary = readLive(p.api.t, p.api.path)
	}
	return p.Planner.Decide(ctx, w, c)
}

func TestRunnerPublishesEveryFiveTurnsAndOnBothRoundBoundaries(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := &summaryAPI{fixtureAPI: fixtureAPI{t: t, cancel: cancel}, path: filepath.Join(dir, "live_summary.json")}
	mouse := game.Mouse{ID: "m", HP: 100, Speed: 5, Position: game.Point{453, 454}, Pocket: game.Pocket{Coins: 2}}
	for _, turn := range []int{3, 4, 5, 5, 6, 7} {
		s := game.Snapshot{RoundID: "first", TurnNo: turn, NextTurnIn: .23, Mice: []game.Mouse{mouse}}
		if turn == 5 {
			s.Moves = []game.MoveResult{{MouseID: "m", Reason: "invalid"}}
		}
		if turn >= 6 {
			s.Mice[0].HP = 25
		}
		f.arenas = append(f.arenas, s)
	}
	f.arenas = append(f.arenas, game.Snapshot{RoundID: "second", TurnNo: 1, NextTurnIn: .23})
	r := Runner{API: f, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Planner: &summaryPlanner{api: f},
		Recorder: record.New(dir), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(f.beforeMove) != 5 || f.beforeMove[0] != nil || f.beforeMove[1] != nil || f.beforeMove[2] != nil {
		t.Fatal("unexpected publication before turn five", f.beforeMove)
	}
	for i, s := range []*liveSummary{f.beforeMove[3], f.beforeMove[4], f.atBoundary} {
		turn := []int{5, 5, 7}[i]
		if s == nil || s.RoundID != "first" || s.TurnNo != turn || s.ActiveMice != 1 || s.CoinsCarried != 2 ||
			s.BestMousePos == nil || *s.BestMousePos != mouse.Position || s.MinDistToCenter == nil || *s.MinDistToCenter != 2.2 ||
			s.KnownCells != 1 || s.Trips != 1 || s.InvalidMoves != 1 || s.DamageEvents.Ball != 1 ||
			!slices.Equal(s.UnknownKeys, []string{"enemy[].future"}) {
			t.Fatal("first round", turn, s)
		}
		if turn == 5 && (s.N429 != 1 || s.KnownTraps != 0) ||
			turn == 7 && (s.N429 != 2 || s.KnownTraps != 1 || s.DamageEvents.Teleport != 1) {
			t.Fatal("recovering the rolling log after HTTP 429", turn, s)
		}
	}
	s := f.inLobby
	if s == nil || s.RoundID != "second" || s.TurnNo != 1 || s.ActiveMice != 0 || s.Trips != 0 ||
		s.BestMousePos != nil || s.MinDistToCenter != nil || s.N429 != 0 || s.InvalidMoves != 0 ||
		s.DamageEvents.Ball != 0 || s.UnknownKeys == nil || len(s.UnknownKeys) != 0 {
		t.Fatal("second round was not finalized before the next lobby poll", s)
	}
}
