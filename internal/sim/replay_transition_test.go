package sim

import (
	"bytes"
	"context"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestReplayTransitionsUsesBeforeAndReportsCoverage(t *testing.T) {
	p, q, z := point{16, 20}, point{17, 20}, point{19, 20}
	mk := func(turn int, pos point, cells []point) game.Snapshot {
		size := [2]int{61, 61}
		return game.Snapshot{Size: &size, RoundID: "fixture", TurnNo: turn, Cells: cells, Mice: []game.Mouse{{ID: "m", Position: pos, HP: 100, Facing: game.Right, Speed: 5}}}
	}
	pair := func(before, after game.Snapshot, path []point, ack string, extra ...game.Snapshot) []transitionReport {
		t.Helper()
		raw := func(v any) json.RawMessage {
			b, e := json.Marshal(v)
			if e != nil {
				t.Fatal(e)
			}
			return b
		}
		var in, out bytes.Buffer
		enc := json.NewEncoder(&in)
		frame := func(s game.Snapshot) {
			if err := enc.Encode(record.Entry{Kind: "arena", RoundID: s.RoundID, TurnNo: s.TurnNo, HTTPStatus: 200, RawResp: raw(s)}); err != nil {
				t.Fatal(err)
			}
		}
		frame(before)
		cmd := game.Command{RoundID: before.RoundID, TurnNo: before.TurnNo, Mice: []game.MouseAction{{ID: "m", Path: path}}}
		if err := enc.Encode(record.Entry{Kind: "move", RoundID: cmd.RoundID, TurnNo: cmd.TurnNo, HTTPStatus: 200, RawReq: raw(cmd), RawResp: json.RawMessage(ack)}); err != nil {
			t.Fatal(err)
		}
		for _, s := range extra {
			frame(s)
		}
		frame(after)
		if err := ReplayTransitions(context.Background(), &in, &out, TransitionOptions{RoundID: "fixture", FromTurn: -1, ThroughTurn: -1, Rules: DefaultRules()}); err != nil {
			t.Fatal(err)
		}
		var got []transitionReport
		dec := json.NewDecoder(&out)
		for {
			var r transitionReport
			err := dec.Decode(&r)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, r)
		}
		return got
	}
	const ok = `{"code":0,"errors":[]}`
	t.Run("conditional-match", func(t *testing.T) {
		after := mk(5, q, []point{p, q})
		alive := true
		after.Moves = []game.MoveResult{{MouseID: "m", Action: "move", Requested: 1, Steps: 1, Completed: true, Alive: &alive, Position: &q, Facing: game.Right}}
		r := pair(mk(4, p, []point{p, q}), after, []point{q}, ok)[0]
		if r.Status != "conditional_match" || r.Compared != 1 || len(r.Limitations) == 0 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("missing-path-is-partial", func(t *testing.T) {
		r := pair(mk(4, p, []point{p, q}), mk(5, q, []point{p, q}), []point{q}, ok)[0]
		if r.Status != "conditional_partial" || r.PathUnobserved != 1 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("round-interrupts-contiguous-pair", func(t *testing.T) {
		other := mk(35, p, []point{p})
		other.RoundID = "other"
		r := pair(mk(4, p, []point{p, q}), mk(5, q, []point{p, q}), []point{q}, ok, other)[0]
		if r.Status != "unobserved" || r.Reason != "no_consecutive_arena" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("future-and-post-duplicate-do-not-fill-unknown", func(t *testing.T) {
		r := pair(mk(4, p, []point{p}), mk(5, q, []point{p, q}), []point{q}, ok, mk(4, p, []point{p, q}))[0]
		if r.Status != "unobserved" || r.Reason != "unverified_path_geometry" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("observed-state-mismatch", func(t *testing.T) {
		r := pair(mk(4, p, []point{p, q, z}), mk(5, z, []point{p, q, z}), []point{q}, ok)[0]
		if r.Status != "conditional_mismatch" || len(r.Differences) != 1 || r.Differences[0].Field != "position" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("application-rejection-is-not-a-transition", func(t *testing.T) {
		r := pair(mk(4, p, []point{p, q}), mk(5, p, []point{p, q}), []point{q}, `{"code":0,"errors":["invalid"]}`)[0]
		if r.Status != "unobserved" || r.Reason != "command_not_confirmed" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("no-arena-gap-inference", func(t *testing.T) {
		r := pair(mk(4, p, []point{p, q}), mk(6, q, []point{p, q}), []point{q}, ok)[0]
		if r.Status != "unobserved" || r.Reason != "no_consecutive_arena" {
			t.Fatalf("%+v", r)
		}
	})
}
func TestReplayTransitionsNeedsAnInputAttempt(t *testing.T) {
	var out bytes.Buffer
	if ReplayTransitions(context.Background(), strings.NewReader(""), &out, TransitionOptions{FromTurn: -1, ThroughTurn: -1}) == nil {
		t.Fatal("empty result was treated as a replay")
	}
}

func TestReplayTransitionsVisibleBallIndependentOfMouseModel(t *testing.T) {
	from, to := point{30, 30}, point{30, 28}
	floor := []point{{30, 30}, {30, 29}, {30, 28}, {30, 27}, {30, 26}}
	before := game.Snapshot{Cells: floor, Traps: []game.VisibleTrap{{Position: from, Facing: game.Up, Type: "ball"}}}
	after := game.Snapshot{Cells: floor, Traps: []game.VisibleTrap{{Position: to, Facing: game.Down, Type: "ball"}}}
	known := map[game.Point]bool{{30, 25}: false}
	for _, p := range floor {
		known[p] = true
	}
	r := projectVisibleBall(before, after, known, nil)
	if r == nil || r.Status != "conditional_mismatch" || r.EndReference != from || r.InitiallyActive {
		t.Fatalf("%+v", r)
	}
	before.Traps[0].Active = true
	r = projectVisibleBall(before, after, known, nil)
	if r == nil || r.Status != "conditional_match" || r.EndReference != to || r.FacingReference != game.Down {
		t.Fatalf("%+v", r)
	}
	delete(known, point{30, 25})
	if r = projectVisibleBall(before, after, known, nil); r != nil {
		t.Fatalf("opaque geometry is not a bounce observation: %+v", r)
	}
}
