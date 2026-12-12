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

// All exchanges stay in process. The last slow turn spends its actual token
// wait and RTT, so a planner that overruns the reserve loses the POST.
type moveBudgetProbe struct {
	fixtureAPI
	turnEnd time.Time
	slow    bool
}

func (p *moveBudgetProbe) GetArena(ctx context.Context) (api.ArenaResp, api.RawHTTP, error) {
	s, raw, err := p.fixtureAPI.GetArena(ctx)
	if !p.slow {
		raw.Latency = 1370 * time.Millisecond
		raw.TS = time.Now().Add(-raw.Latency)
	}
	p.turnEnd = receivedAt(raw).Add(time.Duration(s.NextTurnIn * float64(time.Second)))
	return s, raw, err
}

func (p *moveBudgetProbe) PostMoveDelay() time.Duration {
	if p.slow && p.arenasRead == len(p.arenas) {
		return 80 * time.Millisecond
	}
	return 0
}

func (p *moveBudgetProbe) PreMoveLogDelay() time.Duration { return p.PostMoveDelay() }

func (p *moveBudgetProbe) Decide(ctx context.Context, w *game.World, _ game.Config) game.TickDecision {
	d, ok := ctx.Deadline()
	rtt := 50 * time.Millisecond
	if p.posts > 0 {
		rtt = 300 * time.Millisecond
	}
	want := p.turnEnd.Add(-postReserve - rtt - p.PostMoveDelay())
	if !ok || !d.Equal(want) || ctx.Err() != nil {
		p.t.Fatalf("T%d planner deadline %v, want %v (%v)", w.TurnNo, d, want, ctx.Err())
	}
	if !p.slow && time.Until(d) < time.Second {
		p.t.Fatal("cold arena exhausted the planning budget", time.Until(d))
	}
	p.sequence = append(p.sequence, "plan")
	if p.PostMoveDelay() > 0 {
		sleep(ctx, time.Until(d.Add(-5*time.Millisecond)))
	}
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo}}
}

func (p *moveBudgetProbe) PostMove(ctx context.Context, cmd api.MoveReq) (api.MoveResp, api.RawHTTP, error) {
	d, ok := ctx.Deadline()
	if !ok || !d.Equal(p.turnEnd.Add(-moveMargin)) {
		p.t.Fatal("wrong move deadline", d)
	}
	if p.slow {
		if err := sleep(ctx, p.PostMoveDelay()+300*time.Millisecond); err != nil || !time.Now().Before(d) {
			p.t.Fatal("late POST", err)
		}
	}
	r, raw, err := p.fixtureAPI.PostMove(ctx, cmd)
	if p.slow {
		raw.Latency = 300 * time.Millisecond
	}
	return r, raw, err
}

func TestPostMoveDeadlineColdArenaAndWarmRTT(t *testing.T) {
	for _, name := range []string{"cold T1", "warm 300ms with token wait"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			p := &moveBudgetProbe{fixtureAPI: fixtureAPI{t: t, cancel: cancel}, slow: name != "cold T1"}
			p.arenas = []game.Snapshot{{RoundID: "r", TurnNo: 1, NextTurnIn: 1.35}}
			if p.slow {
				p.arenas[0].NextTurnIn = .57
				p.arenas = append(p.arenas, game.Snapshot{RoundID: "r", TurnNo: 2, NextTurnIn: .63},
					game.Snapshot{RoundID: "r", TurnNo: 3, NextTurnIn: .96, Moves: []game.MoveResult{{Reason: "trap"}}})
			}
			for i := range p.arenas {
				p.arenas[i].Mice = []game.Mouse{{ID: "a", HP: 100}}
			}
			p.stopAfter = len(p.arenas)
			r := Runner{API: p, Planner: p, Config: &game.ConfigFile{Path: "../../configs/bot.json"}, Recorder: record.New(t.TempDir()), Out: io.Discard, Log: log.New(io.Discard, "", 0)}
			err := r.Run(ctx)
			want := []string{"rounds"}
			for range p.arenas {
				want = append(want, "arena", "plan", "move")
			}
			if !errors.Is(err, context.Canceled) || !slices.Equal(p.sequence, want) {
				t.Fatal(err, p.sequence)
			}
		})
	}
}

func TestWarmPostWindowAndShortDeadline(t *testing.T) {
	var r Runner
	observe := func(latency time.Duration, cold bool) {
		r.observePost(context.Background(), api.RawHTTP{TS: time.Now(), Latency: latency, ColdConnection: cold}, nil)
	}
	observe(time.Second, true)
	if r.postRTT() != 50*time.Millisecond {
		t.Fatal("cold POST entered window")
	}
	for i := 1; i <= 20; i++ {
		observe(time.Duration(i)*20*time.Millisecond, false)
	}
	if r.postRTT() != 380*time.Millisecond {
		t.Fatal("p95", r.postRTT())
	}
	for range 20 {
		observe(time.Millisecond, false)
	}
	if r.postRTT() != 20*time.Millisecond {
		t.Fatal("window failed to expire or missed minimum", r.postRTT())
	}
	now := time.Now()
	end := now.Add(moveMargin + 60*time.Millisecond)
	if d := planDeadline(now, end, time.Second); !d.After(now) || !d.Before(end.Add(-moveMargin)) {
		t.Fatal("no planning window for fallback", d)
	}
}
