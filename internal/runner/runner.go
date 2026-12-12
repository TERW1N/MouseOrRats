package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

type API interface {
	GetRounds(context.Context) (api.RoundsResp, api.RawHTTP, error)
	GetArena(context.Context) (api.ArenaResp, api.RawHTTP, error)
	PostMove(context.Context, api.MoveReq) (api.MoveResp, api.RawHTTP, error)
	PostMoveDelay() time.Duration
	GetLogs(context.Context) ([]api.LogMessage, api.RawHTTP, error)
}
type Runner struct {
	BaseURL             string
	API                 API
	Config              *game.ConfigFile
	Planner             game.Planner
	Recorder            *record.Recorder
	Out                 io.Writer
	Log                 *log.Logger
	postRTTs            [20]time.Duration
	postCount, nextPost int
	postBackoff         time.Duration
	postBackoffClear    int
}
type schedule struct {
	active       bool
	end          time.Time
	offset, wait time.Duration
}

func scheduleFrom(r api.RoundsResp, received time.Time) schedule {
	now := r.Now
	if now.IsZero() {
		now = received
	}
	s := schedule{offset: now.Sub(received), wait: 7 * time.Second}
	for _, round := range r.Rounds {
		if round.Status == "active" {
			s.active, s.end = true, round.EndAt
			return s
		}
		until := round.StartAt.Sub(now)
		if until > 0 && until < s.wait {
			s.wait = until
		}
	}
	return s
}

const earlyLogTimeout = 220 * time.Millisecond
const plannerReserve = 250 * time.Millisecond
const postReserve = 150 * time.Millisecond
const moveMargin = 40 * time.Millisecond

func (r *Runner) observePost(ctx context.Context, raw api.RawHTTP, err error) {
	// The client stamps TS only after acquiring its limiter token.
	if raw.TS.IsZero() {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			r.postBackoffClear = 0
			if errors.Is(err, context.DeadlineExceeded) {
				r.postBackoff = max(300*time.Millisecond, min(700*time.Millisecond, max(2*r.postBackoff, raw.Latency)))
			}
		}
		return
	}
	if raw.ColdConnection || raw.Latency <= 0 {
		r.postBackoffClear = 0
		return
	}
	r.postRTTs[r.nextPost] = raw.Latency
	r.nextPost = (r.nextPost + 1) % len(r.postRTTs)
	r.postCount = min(r.postCount+1, len(r.postRTTs))
	if r.postBackoff > 0 {
		r.postBackoffClear++
		if r.postBackoffClear >= 2 {
			r.postBackoff, r.postBackoffClear = 0, 0
		}
	}
}

func (r *Runner) postRTT() time.Duration {
	if r.postCount == 0 {
		return max(50*time.Millisecond, r.postBackoff)
	}
	samples := r.postRTTs
	slices.Sort(samples[:r.postCount])
	return max(20*time.Millisecond, samples[r.postCount-1-r.postCount/20], r.postBackoff)
}

func planDeadline(now, turnEnd time.Time, postBudget time.Duration) time.Time {
	deadline := turnEnd.Add(-postBudget)
	if !deadline.After(now) && turnEnd.Add(-moveMargin).Sub(now) >= 60*time.Millisecond {
		return now.Add(15 * time.Millisecond)
	}
	return deadline
}

func decide(ctx context.Context, p game.Planner, w *game.World, cfg game.Config) (game.TickDecision, []string) {
	d := p.Decide(ctx, w, cfg)
	d, notes := rules.ValidateAndSanitize(w, d)
	if ctx.Err() != nil {
		notes = append(notes, "planner deadline reached")
	}
	return d, notes
}
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(max(0, d))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func sleepAfterTurn(ctx context.Context, received time.Time, next float64) error {
	if next <= 0 {
		return sleep(ctx, 150*time.Millisecond)
	}
	return sleep(ctx, time.Until(received.Add(time.Duration(next*float64(time.Second))+50*time.Millisecond)))
}
func receivedAt(raw api.RawHTTP) time.Time {
	if raw.TS.IsZero() {
		return time.Now()
	}
	return raw.TS.Add(raw.Latency)
}
func summary(out io.Writer, w *game.World, rtt time.Duration, notes []string) {
	coins, problems := 0, len(notes)
	for _, m := range w.Mice {
		coins += m.Pocket.Coins
	}
	for _, m := range w.Moves {
		if !m.Completed || m.Reason != "" {
			problems++
		}
	}
	exit := "?"
	switch {
	case len(w.Confirmed) > 0:
		exit = fmt.Sprintf("confirmed%v", w.Confirmed[0])
	case len(w.Candidates) > 0:
		exit = fmt.Sprintf("candidate%v", w.Candidates[0])
	case w.Estimate.Valid:
		exit = fmt.Sprintf("~%v", w.Estimate.Center)
	}
	fmt.Fprintf(out, "[%d] mice=%d coins=%d knownCells=%d exit=%s rtt=%dms nextIn=%.2fs reasonErrors=%d\n",
		w.TurnNo, len(w.Mice), coins, len(w.Grid), exit, rtt.Milliseconds(), w.NextTurnIn, problems)
}
func (r *Runner) Run(ctx context.Context) (err error) {
	if r.Config == nil {
		r.Config = &game.ConfigFile{Value: game.DefaultConfig()}
	}
	var t world.Tracker
	var live *roundTelemetry
	var wantLogs bool
	summaryPath := filepath.Join(r.Recorder.Dir(), "live_summary.json")
	flushSummary := func() {
		if live == nil || live.id == "" || live.id != t.World.RoundID {
			return
		}
		if err := live.write(summaryPath, &t); err != nil {
			r.Log.Printf("live_summary.json warning: %v", err)
		}
	}
	appendHTTP := func(e record.Entry) error {
		if live != nil {
			live.observe(e)
		}
		return r.Recorder.Append(e)
	}
	defer func() {
		flushSummary()
		if closeErr := r.Recorder.Close(); closeErr != nil {
			if errors.Is(err, context.Canceled) {
				err = closeErr
			} else {
				err = errors.Join(err, closeErr)
			}
		}
	}()
	exitPath := filepath.Join(r.Recorder.Dir(), "known_exit.json")
	known, loadErr := readKnownExit(exitPath)
	if loadErr != nil {
		r.Log.Printf("load known exit: %v", loadErr)
	}
	saved := known
	base := strings.TrimRight(r.BaseURL, "/")
	saveExit := func(hadConfirmed bool) {
		w := &t.World
		if len(w.Confirmed) > 0 || hadConfirmed {
			known = knownExit{RoundID: w.RoundID, BaseURL: base, MapSize: w.MapSize(), MapScaleHint: w.Estimate.Radius, ConfirmedCells: slices.Clone(w.Confirmed)}
		}
		if !known.equal(saved) {
			if err := writeKnownExit(exitPath, known); err != nil {
				r.Log.Printf("save known exit: %v", err)
			} else {
				saved = known
			}
		}
	}
	var sched schedule
	var refresh time.Time
	for ctx.Err() == nil {
		var rounds *record.Entry
		if !time.Now().Before(refresh) {
			resp, raw, err := r.API.GetRounds(ctx)
			entry := record.Exchange("rounds", t.World.RoundID, t.World.TurnNo, raw, err)
			rounds = &entry
			sched = scheduleFrom(resp, receivedAt(raw))
			if err != nil || !sched.active {
				if e := appendHTTP(entry); e != nil {
					return e
				}
				if err == nil && !sched.active {
					flushSummary()
					live = nil
				}
				if err != nil {
					if raw.Status == 401 || raw.Status == 403 {
						return err
					}
					r.Log.Printf("rounds: %v", err)
				}
				if err := sleep(ctx, sched.wait); err != nil {
					return err
				}
				continue
			}
			refresh = time.Now().Add(time.Minute)
			if !sched.end.IsZero() {
				refresh = minTime(refresh, sched.end.Add(-sched.offset))
			}
		}
		s, raw, arenaErr := r.API.GetArena(ctx)
		id, turn := t.World.RoundID, t.World.TurnNo
		if arenaErr == nil {
			id, turn = s.RoundID, s.TurnNo
		}
		if arenaErr == nil && live != nil && live.id != "" && live.id != id {
			flushSummary()
			live = nil
		}
		if live == nil {
			live = &roundTelemetry{unknownKeys: make(map[string]bool)}
			wantLogs = false
		}
		if arenaErr == nil && live.id == "" {
			live.id, live.nextSummary = id, (turn+4)/5*5
		}
		if rounds != nil {
			rounds.RoundID, rounds.TurnNo = id, turn
			if err := appendHTTP(*rounds); err != nil {
				return err
			}
		}
		arenaEntry := record.Exchange("arena", id, turn, raw, arenaErr)
		if arenaErr == nil && (id != t.World.RoundID || turn > t.World.TurnNo) {
			if err := r.Config.Reload(); err != nil {
				r.Log.Printf("config warning: %v; using last valid settings", err)
			}
			if id != t.World.RoundID && known.seed(&t, base, s) {
				arenaEntry.Debug = &record.Debug{Confirmed: known.ConfirmedCells, ExitRoundID: known.RoundID}
			}
		}
		if err := appendHTTP(arenaEntry); err != nil {
			return err
		}
		if arenaErr != nil {
			if raw.Status == 401 || raw.Status == 403 {
				return arenaErr
			}
			r.Log.Printf("arena: %v", arenaErr)
			if raw.Status == 400 || raw.Status == 404 {
				refresh = time.Time{}
			}
			if err := sleep(ctx, time.Second); err != nil {
				return err
			}
			continue
		}
		received := receivedAt(raw)
		if t.World.RoundID == id && t.World.TurnNo >= turn {
			if t.World.TurnNo == turn {
				hadConfirmed := len(t.World.Confirmed) > 0
				t.UpdateTimed(s, received.Add(sched.offset), t.World.RoundEndAt, r.Config.Value, raw.Latency)
				saveExit(hadConfirmed)
			}
			if err := sleepAfterTurn(ctx, received, s.NextTurnIn); err != nil {
				return err
			}
			continue
		}
		cfg := r.Config.Value
		end := sched.end
		if t.World.RoundID != "" && t.World.RoundID != id && rounds == nil {
			// The opaque arena ID can change before the cached schedule expires.
			// Refresh on the next poll and avoid using the old endAt this turn.
			refresh = time.Time{}
			end = time.Time{}
		}
		hadConfirmed := t.World.RoundID == id && len(t.World.Confirmed) > 0
		early := game.EarlyLogs(t.World.Snapshot, s)
		wantLogs = t.UpdateTimed(s, received.Add(sched.offset), end, cfg, raw.Latency) || wantLogs || early || slices.ContainsFunc(s.Moves, moveNeedsLogs)
		for _, m := range s.Moves {
			if m.Reason == "invalid" {
				live.invalidMoves++
			}
		}
		pollLogs := func(logCtx context.Context) error {
			logs, exchange, e := r.API.GetLogs(logCtx)
			if err := appendHTTP(record.Exchange("logs", id, turn, exchange, e)); err != nil {
				return err
			}
			if e == nil {
				t.ApplyLogs(logs)
				wantLogs = t.PendingDisappearances() > 0
			} else {
				r.Log.Printf("logs: %v", e)
			}
			return nil
		}
		turnEnd := received.Add(time.Duration(s.NextTurnIn * float64(time.Second)))
		if !end.IsZero() {
			turnEnd = minTime(turnEnd, end.Add(-sched.offset))
		}
		if deadline, ok := ctx.Deadline(); ok {
			turnEnd = minTime(turnEnd, deadline)
		}
		postRTT := r.postRTT()
		polled := false
		if quota, ok := r.API.(interface{ PreMoveLogDelay() time.Duration }); early && ok {
			reserve := earlyLogTimeout + plannerReserve + postReserve + postRTT
			delay := quota.PreMoveLogDelay()
			if time.Until(turnEnd) >= delay+reserve {
				if delay > 0 {
					if err := sleep(ctx, delay); err != nil {
						return err
					}
				}
				if time.Until(turnEnd) >= reserve && quota.PreMoveLogDelay() == 0 {
					short, cancel := context.WithTimeout(ctx, earlyLogTimeout)
					err := pollLogs(short)
					cancel()
					if err != nil {
						return err
					}
					polled = true
				}
			}
		}
		planCtx, endPlan := context.WithDeadline(ctx, planDeadline(time.Now(), turnEnd, postReserve+postRTT+r.API.PostMoveDelay()))
		d, notes := decide(planCtx, r.Planner, &t.World, cfg)
		endPlan()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, n := range notes {
			r.Log.Print(n)
		}
		var move api.RawHTTP
		var moveErr error
		if len(s.Mice) > 0 || d.Command.Recall {
			moveCtx, endMove := context.WithDeadline(ctx, turnEnd.Add(-moveMargin))
			moveErr = moveCtx.Err()
			if moveErr == nil {
				_, move, moveErr = r.API.PostMove(moveCtx, d.Command)
				r.observePost(ctx, move, moveErr)
			}
			endMove()
			if err := appendHTTP(record.Exchange("move", id, turn, move, moveErr)); err != nil {
				return err
			}
			if moveErr == nil {
				t.Remember(d.Command)
			} else {
				r.Log.Printf("move [%d]: %v", turn, moveErr)
				notes = append(notes, moveErr.Error())
			}
		}
		if remaining := time.Until(turnEnd); wantLogs && !polled && ctx.Err() == nil && remaining >= postReserve {
			short, cancel := context.WithDeadline(ctx, minTime(time.Now().Add(earlyLogTimeout), turnEnd.Add(-120*time.Millisecond)))
			err := pollLogs(short)
			cancel()
			if err != nil {
				return err
			}
		}
		w := &t.World
		saveExit(hadConfirmed)
		e := record.Entry{Kind: "tick_summary", TS: time.Now(), RoundID: id, TurnNo: turn, LatencyMs: float64(raw.Latency) / float64(time.Millisecond),
			Debug: &record.Debug{Goals: d.Goals, Estimate: w.Estimate, Candidates: w.Candidates, Confirmed: w.Confirmed, Spawns: t.Spawns, Expedition: w.Expedition, Warnings: notes}}
		if err := r.Recorder.Append(e); err != nil {
			return err
		}
		if turn >= live.nextSummary {
			flushSummary()
			live.nextSummary = turn - turn%5 + 5
		}
		summary(r.Out, w, raw.Latency, notes)
		if moveErr != nil {
			if move.Status == 401 || move.Status == 403 {
				return moveErr
			}
			// Re-read the arena immediately. A duplicate snapshot is never posted twice.
			continue
		}
		if err := sleepAfterTurn(ctx, received, s.NextTurnIn); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func moveNeedsLogs(m game.MoveResult) bool { return game.MoveNeedsLogs(m) }

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
