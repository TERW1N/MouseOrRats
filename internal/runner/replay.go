package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/world"
)

// Replay runs the current planner offline. Feed the original accepted commands
// to the tracker because the next recorded snapshot reflects those commands.
func Replay(ctx context.Context, in io.Reader, out io.Writer, p game.Planner, cfg game.Config) error {
	var t world.Tracker
	var sched schedule
	var pending bool
	var latency time.Duration
	flush := func() error {
		if !pending {
			return nil
		}
		pending = false
		planCtx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
		d, notes := decide(planCtx, p, &t.World, cfg)
		cancel()
		summary(out, &t.World, latency, notes)
		return json.NewEncoder(out).Encode(d.Command)
	}
	err := record.Read(in, func(e record.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pending && (e.Kind == "move" || e.Kind == "tick_summary") && e.RoundID == t.World.RoundID && e.TurnNo == t.World.TurnNo {
			if err := flush(); err != nil {
				return err
			}
		}
		if !e.OK() {
			return nil
		}
		rtt := time.Duration(e.LatencyMs * float64(time.Millisecond))
		received := e.TS.Add(rtt)
		switch e.Kind {
		case "rounds":
			var r api.RoundsResp
			if err := json.Unmarshal(e.RawResp, &r); err != nil {
				return err
			}
			sched = scheduleFrom(r, received)
		case "arena":
			var s api.ArenaResp
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return err
			}
			if s.RoundID == "" {
				return fmt.Errorf("arena has no roundId")
			}
			if s.RoundID == t.World.RoundID && s.TurnNo <= t.World.TurnNo {
				if s.TurnNo == t.World.TurnNo {
					t.UpdateTimed(s, received.Add(sched.offset), t.World.RoundEndAt, cfg, rtt)
				}
				return nil
			}
			if err := flush(); err != nil {
				return err
			}
			if s.RoundID != t.World.RoundID && e.Debug != nil && e.Debug.ExitRoundID == s.RoundID {
				t.SeedExit(s.RoundID, s.MapSize(), e.Debug.Confirmed)
			}
			t.UpdateTimed(s, received.Add(sched.offset), sched.end, cfg, rtt)
			latency, pending = rtt, true
		case "move":
			var cmd api.MoveReq
			if err := json.Unmarshal(e.RawReq, &cmd); err != nil {
				return err
			}
			t.Remember(cmd)
		case "logs":
			var msgs []api.LogMessage
			if err := json.Unmarshal(e.RawResp, &msgs); err != nil {
				return err
			}
			t.ApplyLogs(msgs)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}
