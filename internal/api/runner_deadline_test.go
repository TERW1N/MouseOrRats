package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/runner"
)

type memoryServer func(*http.Request) (*http.Response, error)

func (f memoryServer) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type quotaProbe struct {
	*api.Client
	t       *testing.T
	turnEnd time.Time
	turn    int
	cancel  context.CancelFunc
	order   [3][]string
	delay   [3]time.Duration
}

func (q *quotaProbe) GetArena(ctx context.Context) (api.ArenaResp, api.RawHTTP, error) {
	s, raw, err := q.Client.GetArena(ctx)
	q.turn = s.TurnNo
	q.turnEnd = raw.TS.Add(raw.Latency + time.Duration(s.NextTurnIn*float64(time.Second)))
	q.delay[q.turn] = q.Client.PreMoveLogDelay()
	return s, raw, err
}
func (q *quotaProbe) GetLogs(ctx context.Context) ([]api.LogMessage, api.RawHTTP, error) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 220*time.Millisecond || deadline.After(q.turnEnd) {
		q.t.Fatal("unbounded logs", q.turn, deadline)
	}
	if slices.Contains(q.order[q.turn], "move") && deadline.After(q.turnEnd.Add(-120*time.Millisecond)) {
		q.t.Fatal("post-move logs crossed the reserve")
	}
	q.order[q.turn] = append(q.order[q.turn], "logs")
	return q.Client.GetLogs(ctx)
}
func (q *quotaProbe) PostMove(ctx context.Context, cmd api.MoveReq) (api.MoveResp, api.RawHTTP, error) {
	deadline, ok := ctx.Deadline()
	if !ok || !deadline.Equal(q.turnEnd.Add(-40*time.Millisecond)) {
		q.t.Fatal("wrong move deadline", deadline, q.turnEnd)
	}
	q.order[q.turn] = append(q.order[q.turn], "move")
	r, raw, err := q.Client.PostMove(ctx, cmd)
	if err != nil || raw.TS.IsZero() || raw.TS.Add(raw.Latency).After(deadline) {
		q.t.Fatal(q.turn, r, err)
	}
	if q.turn == 2 {
		q.cancel()
	}
	return r, raw, err
}
func (q *quotaProbe) Decide(ctx context.Context, w *game.World, _ game.Config) game.TickDecision {
	d, ok := ctx.Deadline()
	if !ok || d.After(q.turnEnd.Add(-150*time.Millisecond)) {
		q.t.Fatal("planner spent POST reserve")
	}
	q.order[q.turn] = append(q.order[q.turn], "plan")
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo}}
}

func TestRealLimiterRoundsArenaAndOrdinary1430msTurn(t *testing.T) {
	testEarlyLogBudget(t, 1.43, []string{"plan", "move", "logs"})
}

func TestEarlyLogsWithTwoSpentTokensAnd1750ms(t *testing.T) {
	testEarlyLogBudget(t, 1.75, []string{"logs", "plan", "move"})
}

func testEarlyLogBudget(t *testing.T, firstTurn float64, firstOrder []string) {
	t.Helper()
	client, err := api.New("http://arena.invalid", "test-credential")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var turn int
	api.SetTransportForTest(client, memoryServer(func(req *http.Request) (*http.Response, error) {
		var body any
		switch req.URL.Path {
		case "/api/rounds":
			now := time.Now().Add(2 * time.Hour)
			body = api.RoundsResp{Now: now, Rounds: []api.Round{{Status: "active", EndAt: now.Add(time.Hour)}}}
		case "/api/arena":
			turn++
			left := 1.43
			if turn == 1 {
				left = firstTurn
			}
			body = game.Snapshot{RoundID: "test", TurnNo: turn, Mice: []game.Mouse{{ID: "a", HP: 100}}, NextTurnIn: left, Moves: []game.MoveResult{{Reason: "trap"}}}
		case "/api/logs":
			body = []api.LogMessage{}
		case "/api/move":
			body = api.MoveResp{}
		default:
			t.Fatal(req.URL.Path)
		}
		rec := httptest.NewRecorder()
		if err := json.NewEncoder(rec).Encode(body); err != nil {
			t.Fatal(err)
		}
		return rec.Result(), nil
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	q := &quotaProbe{Client: client, t: t, cancel: cancel}
	r := runner.Runner{API: q, Planner: q, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if q.delay[1] < 850*time.Millisecond || q.delay[2] <= 0 || q.delay[2] > 400*time.Millisecond {
		t.Fatal("unexpected real token delays", q.delay)
	}
	if !slices.Equal(q.order[1], firstOrder) || !slices.Equal(q.order[2], []string{"logs", "plan", "move"}) {
		t.Fatal(q.order)
	}
}
