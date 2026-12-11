package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

type replayPlannerFunc func(context.Context, *game.World, game.Config) game.TickDecision

func (p replayPlannerFunc) Decide(ctx context.Context, w *game.World, cfg game.Config) game.TickDecision {
	return p(ctx, w, cfg)
}

func decisionFixture(turn int) game.Snapshot {
	return game.Snapshot{RoundID: "r", TurnNo: turn, Size: &[2]int{21, 21}, Mice: []game.Mouse{
		{ID: "z", Position: game.Point{12, 12}, HP: 80, Speed: 5, Pocket: game.Pocket{Cheese: 2}},
		{ID: "a", Position: game.Point{2, 2}, HP: 90, Speed: 5, Pocket: game.Pocket{Cheese: 2}},
	}}
}

func decisionArena(t *testing.T, s game.Snapshot) record.Entry {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return record.Entry{Kind: "arena", RoundID: s.RoundID, TurnNo: s.TurnNo, HTTPStatus: 200, RawResp: raw}
}

func decisionMove(s game.Snapshot, req, resp string) record.Entry {
	return record.Entry{Kind: "move", RoundID: s.RoundID, TurnNo: s.TurnNo, HTTPStatus: 200,
		RawReq: json.RawMessage(req), RawResp: json.RawMessage(resp)}
}

func decisionInput(t *testing.T, entries ...record.Entry) *bytes.Buffer {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	for i, e := range entries {
		if e.TS.IsZero() {
			e.TS = time.Unix(100+int64(i), 0).UTC()
		}
		if e.LatencyMs == 0 {
			e.LatencyMs = 5
		}
		if err := enc.Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	return &in
}

func compareFixture(t *testing.T, p replayPlannerFunc, cfg game.Config, entries ...record.Entry) []decisionComparison {
	t.Helper()
	var out bytes.Buffer
	if err := Decisions(context.Background(), decisionInput(t, entries...), &out, p, cfg); err != nil {
		t.Fatal(err)
	}
	var rows []decisionComparison
	for _, line := range bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n")) {
		var row decisionComparison
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("non-JSONL output %q: %v", line, err)
		}
		rows = append(rows, row)
	}
	return rows
}

func replayPlan(w *game.World, actions ...game.MouseAction) game.TickDecision {
	return game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: actions}}
}

func TestDecisionsComparesSanitizedKnownFieldsByMouse(t *testing.T) {
	const ok = `{"code":0,"errors":[]}`
	const path = `[[13,12],[13,13],[12,13],[12,12],[11,12]]`
	const req = `{"roundId":"r","turnNo":7,"mice":[{"id":"a","facing":"left","path":[],"equip":[]},{"id":"z","path":` + path + `,"equip":["belt","cap"]}],"changeRespawn":true}`
	s := decisionFixture(7)
	cfg := game.DefaultConfig()
	cfg.CarryThreshold = 37
	p := replayPlannerFunc(func(ctx context.Context, w *game.World, got game.Config) game.TickDecision {
		if _, ok := ctx.Deadline(); !ok || got.CarryThreshold != 37 {
			t.Fatal("missing planner budget or supplied configuration")
		}
		return replayPlan(w,
			game.MouseAction{ID: "z", Path: []game.Point{{13, 12}, {13, 13}, {12, 13}, {12, 12}, {11, 12}}, Equip: []string{"belt", "cap"}},
			game.MouseAction{ID: "a", Facing: game.Left}, game.MouseAction{ID: "not-in-arena", Facing: game.Up})
	})
	for _, tc := range []struct{ name, request, want string }{
		{"array order between mice, empty optionals, and legacy field", req, "equal_known_fields"},
		{"path order", strings.Replace(req, path, `[[12,13],[13,13],[13,12],[12,12],[11,12]]`, 1), "different"},
		{"equip order", strings.Replace(req, `["belt","cap"]`, `["cap","belt"]`, 1), "different"},
		{"mouse identity", strings.Replace(req, `"id":"z"`, `"id":"b"`, 1), "different"},
		{"orientation", strings.Replace(req, `"left"`, `"right"`, 1), "different"},
		{"heal", strings.Replace(req, `"facing":"left"`, `"heal":1`, 1), "different"},
		{"historical target", strings.Replace(req, `"id":"a"`, `"id":"a","target":"enemy"`, 1), "different"},
		{"historical boost", strings.Replace(req, `"id":"a"`, `"id":"a","boost":true`, 1), "different"},
		{"recall", strings.Replace(req, `"changeRespawn":true`, `"recall":true`, 1), "different"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := compareFixture(t, p, cfg, decisionArena(t, s), decisionMove(s, tc.request, ok))
			if len(rows) != 1 || rows[0].Status != tc.want || rows[0].RoundID != "r" || rows[0].TurnNo != 7 {
				t.Fatal(rows)
			}
			r := rows[0]
			if r.Planned == nil || r.Recorded == nil || len(r.Planned.Mice) != 2 || r.Planned.Mice[0].ID != "a" || r.Planned.Mice[1].ID != "z" ||
				!slices.Equal(r.Warnings, []string{"not-in-arena: unknown mouse"}) {
				t.Fatalf("bad normalized command or sanitization: %+v plan=%+v", r, r.Planned)
			}
			wantDiagnostics := []string{"original_version_unknown", "original_config_unknown"}
			if strings.Contains(tc.request, `"changeRespawn"`) {
				wantDiagnostics = append(wantDiagnostics, "recorded_command_contains_unknown_fields")
			}
			if !slices.Equal(r.Diagnostics, wantDiagnostics) {
				t.Fatalf("provenance must be diagnosed independently of command equality: %v", r.Diagnostics)
			}
		})
	}
}

func TestDecisionsPreservesRequiredMiceListDistinction(t *testing.T) {
	s := decisionFixture(7)
	p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision { return replayPlan(w) })
	for _, tc := range []struct{ req, want string }{
		{`{"roundId":"r","turnNo":7,"mice":[]}`, "equal"},
		{`{"roundId":"r","turnNo":7}`, "different"},
		{`{"roundId":"r","turnNo":7,"mice":[{"id":"a"}]}`, "different"},
	} {
		rows := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s), decisionMove(s, tc.req, `{"code":0,"errors":[]}`))
		if len(rows) != 1 || rows[0].Status != tc.want || rows[0].Planned == nil || rows[0].Planned.Mice == nil {
			t.Fatalf("request %s: %v", tc.req, rows)
		}
	}
}

func TestDecisionsUsesOnlyPreAttemptObservationsAndRemembersOnlyAcceptance(t *testing.T) {
	s := decisionFixture(7)
	preFrame, postFrame, next := s, s, s
	preExit, postExit := game.Point{9, 9}, game.Point{10, 9}
	preTrap, postTrap := game.Point{4, 5}, game.Point{7, 8}
	actualStep, plannedStep := game.Point{12, 11}, game.Point{13, 12}
	preFrame.EvacuationCells = []game.Point{preExit}
	postFrame.EvacuationCells = []game.Point{postExit}
	next.TurnNo++
	next.Moves = []game.MoveResult{{MouseID: "z", Action: "move", Reason: "wall", Requested: 1}}
	pre := record.Entry{Kind: "logs", RoundID: "r", TurnNo: 7, HTTPStatus: 200,
		RawResp: json.RawMessage(`[{"message":"mouse z fell into a hatch at [4 5]"}]`)}
	post := pre
	post.RawResp = json.RawMessage(`[{"message":"mouse z fell into a hatch at [7 8]"}]`)
	for _, tc := range []struct {
		name, response, diagnostic string
		status                     int
		parseErr, debugErr         string
	}{
		{name: "accepted", response: `{"code":0,"errors":[]}`, status: 200},
		{name: "rejected 2xx code", response: `{"code":3,"errors":[]}`, status: 200, diagnostic: "move_rejected"},
		{name: "rejected 2xx errors", response: `{"code":0,"errors":["late"]}`, status: 200, diagnostic: "move_rejected"},
		{name: "HTTP failure", response: `{"code":0}`, status: 429, diagnostic: "move_exchange_failed"},
		{name: "parse failure", response: `{"code":0}`, status: 200, parseErr: "incomplete HTTP body", diagnostic: "move_exchange_failed"},
		{name: "recorder error", response: `{"code":0}`, status: 200, debugErr: "deadline exceeded", diagnostic: "move_exchange_failed"},
		{name: "unverified success", response: `{}`, status: 200, diagnostic: "move_response_unverified"},
		{name: "synthetic code only", response: `{"code":0}`, status: 200, diagnostic: "move_response_unverified"},
		{name: "null errors", response: `{"code":0,"errors":null}`, status: 200, diagnostic: "move_response_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accepted := tc.diagnostic == ""
			calls := []int{}
			p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
				calls = append(calls, w.TurnNo)
				_, sawPre := w.TrapsKnown[preTrap]
				_, sawPost := w.TrapsKnown[postTrap]
				switch w.TurnNo {
				case 7:
					if !sawPre || sawPost || !slices.Contains(w.Confirmed, preExit) || slices.Contains(w.Confirmed, postExit) {
						t.Fatalf("wrong decision cutoff: traps %v, exits %v", w.TrapsKnown, w.Confirmed)
					}
					return replayPlan(w, game.MouseAction{ID: "z", Path: []game.Point{plannedStep}})
				case 8:
					if !sawPre || !sawPost || !slices.Contains(w.Confirmed, postExit) {
						t.Fatalf("post-attempt observations did not reach subsequent turn: traps %v, exits %v", w.TrapsKnown, w.Confirmed)
					}
					if got := w.Grid[actualStep].Kind == game.Wall; got != accepted || w.Grid[plannedStep].Kind == game.Wall {
						t.Fatalf("tracker inferred the wrong wall: Actual=%v, Planned=%v, accepted=%v", w.Grid[actualStep], w.Grid[plannedStep], accepted)
					}
				}
				return replayPlan(w)
			})
			move := decisionMove(s, `{"roundId":"r","turnNo":7,"mice":[{"id":"z","path":[[12,11]]}]}`, tc.response)
			move.HTTPStatus, move.ParseErr, move.Debug = tc.status, tc.parseErr, &record.Debug{Error: tc.debugErr}
			rows := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s), decisionArena(t, preFrame), pre,
				move, post, decisionArena(t, postFrame), decisionArena(t, next),
				decisionMove(next, `{"roundId":"r","turnNo":8,"mice":[]}`, `{"code":0,"errors":[]}`))
			if !slices.Equal(calls, []int{7, 8}) || len(rows) != 2 || rows[1].Status != "equal" {
				t.Fatalf("duplicate or missing decision: calls=%v rows=%+v", calls, rows)
			}
			r := rows[0]
			if accepted {
				if r.Recorded == nil || r.Status != "different" {
					t.Fatal(r)
				}
			} else if r.Recorded != nil || r.Status != "no_accepted_command" || !slices.Contains(r.Diagnostics, tc.diagnostic) {
				t.Fatal(r)
			}
		})
	}
}

func TestDecisionsMissingAttemptPlansConservatively(t *testing.T) {
	s := decisionFixture(7)
	next := s
	next.TurnNo++
	logs := record.Entry{Kind: "logs", RoundID: "r", TurnNo: 7, HTTPStatus: 200,
		RawResp: json.RawMessage(`[{"message":"mouse z fell into a hatch at [4 5]"}]`)}
	p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
		if _, saw := w.TrapsKnown[game.Point{4, 5}]; saw != (w.TurnNo == 8) {
			t.Fatalf("uncertain logs must appear only in later turns, got %v on %d", w.TrapsKnown, w.TurnNo)
		}
		return replayPlan(w)
	})
	rows := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s), logs,
		record.Entry{Kind: "tick_summary", RoundID: "r", TurnNo: 7}, decisionArena(t, next),
		decisionMove(next, `{"roundId":"r","turnNo":8,"mice":[]}`, `{"code":0,"errors":[]}`))
	if len(rows) != 2 || rows[0].Planned == nil || rows[0].Recorded != nil || rows[0].Status != "no_accepted_command" ||
		!slices.Contains(rows[0].Diagnostics, "move_attempt_missing") || rows[1].Status != "equal" {
		t.Fatal(rows)
	}
}

func TestDecisionsDoesNotCompareFirstPlanToAcceptedRetry(t *testing.T) {
	s := decisionFixture(7)
	const req = `{"roundId":"r","turnNo":7,"mice":[]}`
	calls := 0
	p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
		calls++
		return replayPlan(w)
	})
	rows := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s),
		decisionMove(s, req, `{"code":2}`), decisionMove(s, req, `{"code":0,"errors":[]}`))
	if calls != 1 || len(rows) != 1 || rows[0].Recorded == nil || rows[0].Status != "ambiguous_move_attempts" ||
		!slices.Contains(rows[0].Diagnostics, "multiple_move_attempts") {
		t.Fatal(calls, rows)
	}
}

func TestDecisionsDoesNotInferAbsentTurnZero(t *testing.T) {
	s := decisionFixture(0)
	p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision { return replayPlan(w) })
	rows := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s),
		decisionMove(s, `{"roundId":"r","mice":[]}`, `{"code":0,"errors":[]}`))
	if len(rows) != 1 || rows[0].Recorded != nil || rows[0].Status != "no_accepted_command" ||
		!slices.Contains(rows[0].Diagnostics, "recorded_command_unreadable") {
		t.Fatal(rows)
	}
}

func TestDecisionsReportsCorruptRecordsAndCancellation(t *testing.T) {
	p := replayPlannerFunc(func(_ context.Context, _ *game.World, _ game.Config) game.TickDecision {
		t.Fatal("planner should not be reached")
		return game.TickDecision{}
	})
	if err := Decisions(context.Background(), strings.NewReader("{"), io.Discard, p, game.DefaultConfig()); err == nil || !strings.Contains(err.Error(), "JSONL line 1") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Decisions(ctx, decisionInput(t, decisionArena(t, decisionFixture(7))), io.Discard, p, game.DefaultConfig()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDecisionsDropsUnprovenTemporalObservationsAndAcknowledgesAmbiguity(t *testing.T) {
	s := decisionFixture(7)
	req := `{"roundId":"r","turnNo":7,"mice":[]}`
	first := decisionMove(s, req, `{"code":0,"errors":[]}`)
	now := time.Unix(105, 0)
	first.TS = now
	late := record.Entry{Kind: "logs", RoundID: "r", TurnNo: 7, HTTPStatus: 200, TS: now.Add(-time.Second), LatencyMs: 2500,
		RawResp: json.RawMessage(`[{"message":"mouse z fell into a hatch at [4 5]"}]`)}
	future := late
	future.TurnNo = 8
	future.LatencyMs = 50
	future.RawResp = json.RawMessage(`[{"message":"mouse z fell into a hatch at [7 8]"}]`)
	retry := decisionMove(s, req, `{"code":0}`)
	p := replayPlannerFunc(func(_ context.Context, w *game.World, _ game.Config) game.TickDecision {
		if len(w.TrapsKnown) != 0 {
			t.Fatalf("late or future response affected decision: %v", w.TrapsKnown)
		}
		return replayPlan(w)
	})
	r := compareFixture(t, p, game.DefaultConfig(), decisionArena(t, s), late, future, first, retry)[0]
	if r.Status != "ambiguous_move_attempts" || !slices.Contains(r.Diagnostics, "observation_not_proven_before_move") {
		t.Fatalf("%+v", r)
	}
}
