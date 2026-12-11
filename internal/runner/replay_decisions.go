package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/world"
)

type decisionComparison struct {
	RoundID     string        `json:"roundId"`
	TurnNo      int           `json:"turnNo"`
	Status      string        `json:"status"`
	Recorded    *game.Command `json:"recorded"`
	Planned     *game.Command `json:"planned"`
	Diagnostics []string      `json:"diagnostics"`
	Warnings    []string      `json:"warnings,omitempty"`
}

type comparisonTurn struct {
	result                decisionComparison
	observations          []decisionObservation
	uncertainRetry        bool
	unknownRecordedFields bool
	attempts              int
	acceptedAt            int
}

type decisionObservation struct {
	at           time.Time
	requireClock bool
	apply        func()
}

func (t *comparisonTurn) applyObservations(post *time.Time) {
	for _, o := range t.observations {
		if post != nil && (o.requireClock && (post.IsZero() || o.at.IsZero()) || !post.IsZero() && !o.at.IsZero() && o.at.After(*post)) {
			if !slices.Contains(t.result.Diagnostics, "observation_not_proven_before_move") {
				t.result.Diagnostics = append(t.result.Diagnostics, "observation_not_proven_before_move")
			}
			continue
		}
		o.apply()
	}
	t.observations = nil
}

// Decisions compares the current planner's sanitized output with the recorded
// command. It emits one JSONL object per observed turn and never sends a move.
// The first recorded attempt is the decision cutoff, even if it failed. If no
// attempt is recorded, only the first arena and earlier history inform the
// displayed plan: later observations may have arrived after an omitted attempt.
// Equality describes the commands, not the provenance of the original planner.
func Decisions(ctx context.Context, in io.Reader, out io.Writer, p game.Planner, cfg game.Config) error {
	var tracker world.Tracker
	var sched schedule
	var freshRounds bool
	var turn *comparisonTurn
	enc := json.NewEncoder(out)
	plan := func() error {
		if turn.result.Planned != nil {
			return nil
		}
		d, notes := decide(ctx, p, &tracker.World, cfg)
		if err := ctx.Err(); err != nil {
			return err
		}
		planned := normalizeDecisionCommand(d.Command)
		turn.result.Planned, turn.result.Warnings = &planned, notes
		return nil
	}
	observe := func(at time.Time, requireClock bool, apply func()) {
		if turn != nil && turn.result.Planned == nil {
			turn.observations = append(turn.observations, decisionObservation{at, requireClock, apply})
			return
		}
		apply()
	}
	finish := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if turn == nil {
			return nil
		}
		if turn.attempts == 0 {
			turn.result.Diagnostics = append(turn.result.Diagnostics, "move_attempt_missing")
			if err := plan(); err != nil {
				return err
			}
			turn.applyObservations(nil)
		}
		switch {
		case turn.result.Recorded == nil:
			turn.result.Status = "no_accepted_command"
		case turn.acceptedAt != 1 || turn.uncertainRetry:
			// The available plan used information before the first attempt, not
			// necessarily the information available to the accepted retry.
			turn.result.Status = "ambiguous_move_attempts"
		case reflect.DeepEqual(turn.result.Planned, turn.result.Recorded):
			if turn.unknownRecordedFields {
				turn.result.Status = "equal_known_fields"
			} else {
				turn.result.Status = "equal"
			}
		default:
			turn.result.Status = "different"
		}
		return enc.Encode(turn.result)
	}

	err := record.Read(in, func(e record.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		roundsBeforeArena := freshRounds
		freshRounds = false
		switch e.Kind {
		case "rounds":
			if !e.OK() {
				sched = schedule{}
				return nil
			}
			var r api.RoundsResp
			if err := json.Unmarshal(e.RawResp, &r); err != nil {
				return fmt.Errorf("rounds response: %w", err)
			}
			sched, freshRounds = scheduleFrom(r, decisionReceivedAt(e)), true
		case "arena":
			if !e.OK() {
				return nil
			}
			var s game.Snapshot
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return fmt.Errorf("arena response: %w", err)
			}
			if s.RoundID == "" {
				return fmt.Errorf("arena has no roundId")
			}
			observedAt := decisionReceivedAt(e).Add(sched.offset)
			w := &tracker.World
			if s.RoundID == w.RoundID && s.TurnNo <= w.TurnNo {
				if s.TurnNo == w.TurnNo {
					observe(decisionReceivedAt(e), false, func() { tracker.Update(s, observedAt, w.RoundEndAt, cfg) })
				}
				return nil
			}
			if err := finish(); err != nil {
				return err
			}
			end := sched.end
			if s.RoundID != w.RoundID {
				if w.RoundID != "" && !roundsBeforeArena {
					end = time.Time{} // Do not carry an expired round's endAt into a new round.
				}
				// Only the arena marker records the prior cached exit available to
				// the live planner. tick_summary is written after move and logs.
				w.Confirmed, tracker.ExitHint, w.Size = nil, nil, s.Size
				if e.Debug != nil {
					w.Confirmed = e.Debug.Confirmed
					if e.Debug.Estimate.Valid {
						tracker.ExitHint = &e.Debug.Estimate.Center
					}
				}
			}
			tracker.Update(s, observedAt, end, cfg)
			turn = &comparisonTurn{result: decisionComparison{
				RoundID: s.RoundID, TurnNo: s.TurnNo,
				// Recorder entries carry neither a planner revision nor the config
				// (which can be reloaded live each turn).
				Diagnostics: []string{"original_version_unknown", "original_config_unknown"},
			}}
		case "logs":
			if turn == nil || !e.OK() || e.RoundID != turn.result.RoundID || e.TurnNo != turn.result.TurnNo {
				return nil
			}
			var msgs []api.LogMessage
			if err := json.Unmarshal(e.RawResp, &msgs); err != nil {
				return fmt.Errorf("logs response: %w", err)
			}
			observe(decisionReceivedAt(e), true, func() { tracker.ApplyLogs(msgs) })
		case "move":
			if turn == nil || e.RoundID != turn.result.RoundID || e.TurnNo != turn.result.TurnNo {
				return nil
			}
			// Decide before interpreting the response or teaching the tracker
			// about the request. A failed attempt is still a temporal boundary.
			turn.applyObservations(&e.TS)
			if err := plan(); err != nil {
				return err
			}
			turn.attempts++
			if turn.attempts == 2 {
				turn.result.Diagnostics = append(turn.result.Diagnostics, "multiple_move_attempts")
			}
			cmd, diagnostic := acceptedDecisionCommand(e)
			if diagnostic != "" {
				if turn.attempts > 1 && diagnostic != "move_rejected" {
					turn.uncertainRetry = true
				}
				if !slices.Contains(turn.result.Diagnostics, diagnostic) {
					turn.result.Diagnostics = append(turn.result.Diagnostics, diagnostic)
				}
				return nil
			}
			// The next arena reflects the server's accepted command, not the
			// replayed one. In the presence of retries remember the last acceptance.
			tracker.Remember(cmd)
			recorded := normalizeDecisionCommand(cmd)
			turn.unknownRecordedFields = decisionUnknownFields(e.RawReq)
			if turn.unknownRecordedFields && !slices.Contains(turn.result.Diagnostics, "recorded_command_contains_unknown_fields") {
				turn.result.Diagnostics = append(turn.result.Diagnostics, "recorded_command_contains_unknown_fields")
			}
			turn.result.Recorded, turn.acceptedAt = &recorded, turn.attempts
		}
		return nil
	})
	if err != nil {
		return err
	}
	return finish()
}

func decisionReceivedAt(e record.Entry) time.Time {
	return e.TS.Add(time.Duration(e.LatencyMs * float64(time.Millisecond)))
}

func acceptedDecisionCommand(e record.Entry) (game.Command, string) {
	if !e.OK() {
		return game.Command{}, "move_exchange_failed"
	}
	var resp struct {
		Code   *int      `json:"code"`
		Errors *[]string `json:"errors"`
	}
	if err := json.Unmarshal(e.RawResp, &resp); err != nil {
		return game.Command{}, "move_response_unverified"
	}
	if resp.Code != nil && *resp.Code != 0 || resp.Errors != nil && len(*resp.Errors) != 0 {
		return game.Command{}, "move_rejected"
	}
	if resp.Code == nil || resp.Errors == nil {
		// A 2xx status or a synthetic {"code":0} is not proof of acceptance.
		return game.Command{}, "move_response_unverified"
	}
	var req struct {
		game.Command
		Turn *int `json:"turnNo"`
	}
	if err := json.Unmarshal(e.RawReq, &req); err != nil || req.Turn == nil {
		return game.Command{}, "recorded_command_unreadable"
	}
	if req.RoundID != e.RoundID || *req.Turn != e.TurnNo {
		return game.Command{}, "recorded_command_turn_mismatch"
	}
	req.Command.TurnNo = *req.Turn
	return req.Command, ""
}

// Typed normalization must not claim equality of fields it did not parse.
func decisionUnknownFields(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return true
	}
	for k := range fields {
		if !slices.Contains([]string{"roundId", "turnNo", "mice", "recall"}, k) {
			return true
		}
	}
	var mice []map[string]json.RawMessage
	if len(fields["mice"]) > 0 && json.Unmarshal(fields["mice"], &mice) != nil {
		return true
	}
	for _, m := range mice {
		for k := range m {
			if !slices.Contains([]string{"id", "path", "facing", "heal", "target", "boost", "equip"}, k) {
				return true
			}
		}
	}
	return false
}

func normalizeDecisionCommand(cmd game.Command) game.Command {
	cmd.Mice = slices.Clone(cmd.Mice)
	// Order between distinct mice is immaterial. Keep duplicates visible and
	// do not reorder anything within one mouse's action.
	slices.SortStableFunc(cmd.Mice, func(a, b game.MouseAction) int { return strings.Compare(a.ID, b.ID) })
	for i := range cmd.Mice {
		a := &cmd.Mice[i]
		// These two fields are optional on the wire; in contrast, the command's
		// required mice list must not conflate a missing list with an empty one.
		if len(a.Path) == 0 {
			a.Path = nil
		}
		if len(a.Equip) == 0 {
			a.Equip = nil
		}
	}
	return cmd
}
