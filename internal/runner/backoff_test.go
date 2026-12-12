package runner

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
)

// Saturate the real planning deadline. The transport has a constant 300 ms
// wire time, so success depends on the budget set before this turn's plan.
type rttJump struct {
	fixtureAPI
	runner    *Runner
	floors    []time.Duration
	delivered []bool
}

func (p *rttJump) Decide(ctx context.Context, w *game.World, _ game.Config) game.TickDecision {
	p.floors = append(p.floors, p.runner.postBackoff)
	<-ctx.Done()
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo}}
}

func (p *rttJump) PostMove(ctx context.Context, cmd api.MoveReq) (api.MoveResp, api.RawHTTP, error) {
	start := time.Now()
	err := sleep(ctx, 300*time.Millisecond)
	exchange := api.RawHTTP{TS: start, Latency: time.Since(start)}
	p.delivered = append(p.delivered, err == nil)
	if err == nil {
		exchange.Status = 200
	}
	if cmd.TurnNo == len(p.arenas) {
		p.cancel()
	}
	return api.MoveResp{}, exchange, err
}

func TestPostBackoff50To300ms(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	p := &rttJump{fixtureAPI: fixtureAPI{t: t, cancel: cancel}}
	for turn := 1; turn <= 4; turn++ {
		p.arenas = append(p.arenas, game.Snapshot{RoundID: "r", TurnNo: turn, Mice: []game.Mouse{{ID: "a", HP: 100}}, NextTurnIn: .68})
	}
	r := Runner{API: p, Planner: p, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
	p.runner = &r
	for range 19 {
		r.observePost(ctx, api.RawHTTP{TS: time.Now(), Latency: 50 * time.Millisecond}, nil)
	}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !slices.Equal(p.delivered, []bool{false, true, true, true}) || len(p.floors) != 4 ||
		p.floors[0] != 0 || p.floors[1] < 300*time.Millisecond || p.floors[2] != p.floors[1] || p.floors[3] != 0 ||
		r.postRTT() < 300*time.Millisecond {
		t.Fatal("delivery", p.delivered, "backoff", p.floors, "p95", r.postRTT())
	}
	t.Logf("delivery %v, backoff %v, warm p95 %v", p.delivered, p.floors, r.postRTT())
}

func TestPostBackoffStartedRequestsAndConsecutiveWarmSuccesses(t *testing.T) {
	var r Runner
	ctx := context.Background()
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	post := api.RawHTTP{TS: time.Now(), Latency: 350 * time.Millisecond}
	r.observePost(expired, post, context.DeadlineExceeded)
	r.observePost(ctx, api.RawHTTP{}, context.DeadlineExceeded) // limiter, no HTTP start
	if r.postBackoff != 0 || r.postCount != 0 {
		t.Fatal("external or unsent timeout counted")
	}
	for _, want := range []time.Duration{350 * time.Millisecond, 700 * time.Millisecond, 700 * time.Millisecond} {
		r.observePost(ctx, post, context.DeadlineExceeded)
		if r.postRTT() != want || r.postCount != 0 {
			t.Fatal("timeout floor", r.postRTT(), r.postCount)
		}
	}
	r.observePost(ctx, post, nil)
	r.observePost(ctx, post, errors.New("move rejected"))
	r.observePost(ctx, post, nil)
	cold := post
	cold.ColdConnection = true
	r.observePost(ctx, cold, nil)
	r.observePost(ctx, post, nil)
	if r.postBackoff != 700*time.Millisecond || r.postBackoffClear != 1 {
		t.Fatal("non-consecutive successes cleared floor")
	}
	r.observePost(ctx, post, nil)
	if r.postBackoff != 0 || r.postRTT() != post.Latency {
		t.Fatal("did not return to warm p95", r.postRTT())
	}
}
