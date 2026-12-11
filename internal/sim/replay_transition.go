package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

// TransitionOptions limits which transitions are simulated, not the prefix of
// observations read to learn their geometry. A zero diameter never invents a size.
type TransitionOptions struct {
	RoundID                         string
	FromTurn, ThroughTurn, Diameter int
	Rules                           Rules
}

type transitionReport struct {
	RoundID        string           `json:"roundId"`
	TurnNo         int              `json:"turnNo"`
	Status         string           `json:"status"`
	Reason         string           `json:"reason,omitempty"`
	Compared       int              `json:"comparedMice"`
	PathCompared   int              `json:"comparedPaths"`
	PathUnobserved int              `json:"unobservedPaths"`
	Limitations    []string         `json:"limitations,omitempty"`
	Differences    []transitionDiff `json:"differences,omitempty"`
	Ball           *ballTransition  `json:"ballTrajectory,omitempty"`
}
type transitionDiff struct {
	MouseID  string `json:"mouseId"`
	Field    string `json:"field"`
	Sim      any    `json:"sim"`
	Observed any    `json:"observed"`
}

func (r *transitionReport) compare(id, field string, simulated, observed any) {
	if !reflect.DeepEqual(simulated, observed) {
		r.Differences = append(r.Differences, transitionDiff{id, field, simulated, observed})
	}
}

// ReplayTransitions runs isolated one-turn projections from recorded state. The
// next arena is used only as an oracle; state is reset at every input turn.
func ReplayTransitions(ctx context.Context, in io.Reader, out io.Writer, opts TransitionOptions) error {
	enc := json.NewEncoder(out)
	var before *game.Snapshot
	var command *game.Command
	var pending bool
	var mapKnown map[game.Point]bool
	var mapConflict map[game.Point]bool
	var captured = 0
	var reason string
	report := func(next *game.Snapshot) error {
		if before == nil || !pending || before.TurnNo < opts.FromTurn || opts.ThroughTurn >= 0 && before.TurnNo > opts.ThroughTurn {
			return nil
		}
		captured++
		r := transitionReport{RoundID: before.RoundID, TurnNo: before.TurnNo, Status: "unobserved"}
		switch {
		case command == nil:
			r.Reason = reason
		case next == nil || next.RoundID != before.RoundID || next.TurnNo != before.TurnNo+1:
			r.Reason = "no_consecutive_arena"
		default:
			r = projectTransition(*before, *command, *next, mapKnown, mapConflict, opts)
			r.Ball = projectVisibleBall(*before, *next, mapKnown, mapConflict)
		}
		return enc.Encode(r)
	}
	err := record.Read(in, func(entry record.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch entry.Kind {
		case "arena":
			if !entry.OK() {
				return nil
			}
			var s game.Snapshot
			if err := json.Unmarshal(entry.RawResp, &s); err != nil {
				return err
			}
			if s.RoundID == "" {
				return fmt.Errorf("arena missing roundId")
			}
			if before != nil && s.RoundID != before.RoundID {
				if err := report(nil); err != nil {
					return err
				}
				before, command, pending, reason = nil, nil, false, ""
			}
			if opts.RoundID != "" && s.RoundID != opts.RoundID {
				return nil
			}
			if before != nil && s.RoundID == before.RoundID && s.TurnNo < before.TurnNo {
				return nil
			}
			if before == nil || s.RoundID != before.RoundID || s.TurnNo > before.TurnNo {
				if err := report(&s); err != nil {
					return err
				}
				if before == nil || s.RoundID != before.RoundID {
					mapKnown = make(map[game.Point]bool)
					mapConflict = make(map[game.Point]bool)
				}
				command, pending, reason = nil, false, ""
			} else if pending {
				// A re-read after POST is not a newer input state.
				return nil
			}
			set := func(p game.Point, open bool) {
				if o, ok := mapKnown[p]; ok && o != open {
					mapConflict[p] = true
				}
				mapKnown[p] = open
			}
			for _, p := range s.Cells {
				set(p, true)
			}
			for _, p := range s.Walls {
				set(p, false)
			}
			for _, m := range s.Mice {
				set(m.Position, true)
			}
			for _, p := range s.EvacuationCells {
				set(p, true)
			}
			before = &s
		case "move":
			if before == nil || entry.RoundID != before.RoundID || entry.TurnNo != before.TurnNo {
				return nil
			}
			if pending {
				// Retried/ambiguous writes don't establish which command or
				// pre-command snapshot the following arena represents.
				command, reason = nil, "multiple_move_attempts"
				return nil
			}
			pending, reason = true, "command_not_confirmed"
			if !entry.OK() {
				return nil
			}
			var ack struct {
				Code   *int      `json:"code"`
				Errors *[]string `json:"errors"`
			}
			if err := json.Unmarshal(entry.RawResp, &ack); err != nil || ack.Code == nil || *ack.Code != 0 || ack.Errors == nil || len(*ack.Errors) != 0 {
				return nil
			}
			var wire struct {
				RoundID string `json:"roundId"`
				TurnNo  *int   `json:"turnNo"`
			}
			if err := json.Unmarshal(entry.RawReq, &wire); err != nil || wire.RoundID != before.RoundID || wire.TurnNo == nil || *wire.TurnNo != before.TurnNo {
				reason = "recorded_command_unverified"
				return nil
			}
			var c game.Command
			if err := json.Unmarshal(entry.RawReq, &c); err != nil {
				reason = "recorded_command_unverified"
				return nil
			}

			command, pending = &c, true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := report(nil); err != nil {
		return err
	}
	if captured == 0 {
		return fmt.Errorf("no attempts in selected round and turn interval")
	}
	return nil
}

func projectTransition(s game.Snapshot, cmd game.Command, oracle game.Snapshot, known, conflicts map[game.Point]bool, o TransitionOptions) transitionReport {
	r := transitionReport{RoundID: s.RoundID, TurnNo: s.TurnNo, Status: "unobserved"}
	skip := func(why string) transitionReport { r.Reason = why; return r }
	size := s.MapSize()
	n := o.Diameter
	if size != [2]int{} {
		if size[0] != size[1] || n != 0 && n != size[0] {
			return skip("unsupported_board_dimensions")
		}
		n = size[0]
	}
	if n < 51 || n > 2049 || n%2 == 0 {
		return skip("missing_or_unsupported_board_size")
	}
	if len(s.Mice) == 0 || len(s.Mice) > squad || cmd.Recall {
		return skip("unsupported_roster_or_recall")
	}
	if len(s.Enemy) > 0 {
		return skip("visible_rival_commands_missing")
	}
	if len(s.Traps) > 0 {
		return skip("hazard_trajectory_or_timer_unverified")
	}
	if len(s.EvacuationCells) > 0 {
		return skip("evacuation_outcome_not_modeled")
	}
	for _, m := range s.Mice {
		if m.ImmunityTurns > 0 {
			return skip("spawn_state_unverified")
		}
	}
	for _, c := range cmd.Mice {
		if c.Target != "" {
			return skip("rival_commands_missing")
		}
		for _, p := range c.Path {
			if _, ok := known[p]; !ok || conflicts[p] {
				return skip("unverified_path_geometry")
			}
		}
	}
	for _, b := range s.Bags {
		if b.Coins == 0 && b.Cheese == 0 && b.Armor == 0 && b.Belt == 0 && b.Boots == 0 && b.Cap == 0 {
			for _, c := range cmd.Mice {
				for _, p := range c.Path {
					if p == b.Position {
						return skip("loot_contents_unobserved")
					}
				}
			}
			for _, m := range s.Mice {
				if m.Position == b.Position {
					return skip("loot_contents_unobserved")
				}
			}
		}
	}
	a := newArena(n)
	for p, open := range known {
		if a.inSquare(p) && open && !conflicts[p] {
			a.carve(p)
		}
	}
	for _, m := range s.Mice {
		if !a.inside(m.Position) {
			return skip("mouse_outside_modeled_board")
		}
		if a.exit(m.Position) {
			return skip("exit_state_unverified")
		}
	}
	for _, c := range cmd.Mice {
		for _, p := range c.Path {
			if !a.inside(p) || a.exit(p) {
				return skip("boundary_or_exit_state_unverified")
			}
		}
	}
	for _, l := range s.Coins {
		p := point{l[0], l[1]}
		v := a.loose[p]
		v.Coins += l[2]
		a.loose[p] = v
	}
	for _, l := range s.Cheese {
		p := point{l[0], l[1]}
		v := a.loose[p]
		v.Cheese += l[2]
		a.loose[p] = v
	}
	for slot, ps := range [][]point{s.Boots, s.Belts, s.Armors, s.Caps} {
		for _, p := range ps {
			v := a.loose[p]
			parts := [4]*int{&v.Boots, &v.Belt, &v.Armor, &v.Cap}
			*parts[slot]++
			a.loose[p] = v
		}
	}
	for _, b := range s.Bags {
		inv := game.Inventory{Pocket: game.Pocket{Coins: b.Coins, Cheese: b.Cheese}, Equipment: game.Equipment{Armor: b.Armor, Belt: b.Belt, Boots: b.Boots, Cap: b.Cap}}
		if inv != (game.Inventory{}) {
			a.bags[b.Position] = append(a.bags[b.Position], bag{Inventory: inv})
		}
	}
	e := newEngine(a, 42, s.TurnNo+100, []string{"audit"}, 1, o.Rules)
	e.turn, e.roundID, e.teams[0].start = s.TurnNo, s.RoundID, s.TurnNo-20
	for i, m := range s.Mice {
		if m.ID == "" {
			return skip("missing_mouse_id")
		}
		if _, ok := e.ids[m.ID]; ok {
			return skip("duplicate_mouse_id")
		}
		if _, ok := e.occ[m.Position]; ok {
			return skip("overlapping_initial_mice")
		}
		e.units[i] = unit{Mouse: m, live: true}
		e.ids[m.ID] = i
		e.occ[m.Position] = i
	}
	e.Step([]game.Command{cmd})
	r.Status = "conditional_match"
	r.Limitations = []string{"no_hidden_opponents_or_traps", "no_respawn_or_full_round_rng"}
	if size == [2]int{} {
		r.Limitations = append(r.Limitations, "board_size_supplied_by_operator")
	}
	observed := map[string]game.Mouse{}
	for _, m := range oracle.Mice {
		observed[m.ID] = m
	}
	for _, m := range s.Mice {
		got := e.units[e.ids[m.ID]]
		want, ok := observed[m.ID]
		r.Compared++
		r.compare(m.ID, "present", got.live, ok)
		if !ok || !got.live {
			continue
		}
		r.compare(m.ID, "position", got.Position, want.Position)
		r.compare(m.ID, "facing", got.Facing, want.Facing)
		r.compare(m.ID, "hp", got.HP, want.HP)
		r.compare(m.ID, "pocket", got.Pocket, want.Pocket)
		r.compare(m.ID, "equipment", got.Equipment, want.Equipment)
		r.compare(m.ID, "immunityTurns", got.ImmunityTurns, want.ImmunityTurns)
		r.compare(m.ID, "dashCooldown", got.DashCooldown, want.DashCooldown)
	}
	for _, m := range oracle.Mice {
		if _, ok := e.ids[m.ID]; !ok {
			r.compare(m.ID, "newMouse", false, true)
		}
	}
	observedMoves := make(map[string]game.MoveResult, len(oracle.Moves))
	simMoves := make(map[string]game.MoveResult, len(e.teams[0].moves))
	for _, w := range oracle.Moves {
		observedMoves[w.MouseID] = w
	}
	for _, w := range e.teams[0].moves {
		simMoves[w.MouseID] = w
	}
	attempted := make(map[string]bool, len(cmd.Mice))
	for _, c := range cmd.Mice {
		if attempted[c.ID] {
			continue
		}
		attempted[c.ID] = true
		w, ok := observedMoves[c.ID]
		if !ok {
			r.PathUnobserved++
			continue
		}
		g, ok := simMoves[c.ID]
		if !ok {
			r.compare(c.ID, "walk.present", false, true)
			continue
		}
		r.PathCompared++
		r.compare(c.ID, "walk.action", g.Action, w.Action)
		r.compare(c.ID, "walk.requested", g.Requested, w.Requested)
		r.compare(c.ID, "walk.steps", g.Steps, w.Steps)
		r.compare(c.ID, "walk.reason", g.Reason, w.Reason)
		r.compare(c.ID, "walk.completed", g.Completed, w.Completed)
		if w.Alive != nil {
			r.compare(c.ID, "walk.alive", g.Alive, w.Alive)
		}
		if w.Position != nil {
			r.compare(c.ID, "walk.position", g.Position, w.Position)
		}
		if w.Facing != "" {
			r.compare(c.ID, "walk.facing", g.Facing, w.Facing)
		}
	}
	for _, w := range oracle.Moves {
		if _, ok := simMoves[w.MouseID]; !ok && !attempted[w.MouseID] {
			r.compare(w.MouseID, "walk.present", false, true)
		}
	}
	switch {
	case len(r.Differences) > 0:
		r.Status = "conditional_mismatch"
	case r.PathUnobserved > 0:
		r.Status = "conditional_partial"
	}

	return r
}

// Ball position/facing only: a hit may change the next active flag but the
// current engine computes the positional sweep independently of mouse moves.
// The wire format has no ball ID, so this goes in a separate conditional
// diagnostic even where the full mouse transition cannot be judged.
type ballTransition struct {
	Status          string     `json:"status"`
	InitiallyActive bool       `json:"initiallyActive"`
	EndReference    game.Point `json:"endReference"`
	EndObserved     game.Point `json:"endObserved"`
	FacingReference game.Dir   `json:"facingReference"`
	FacingObserved  game.Dir   `json:"facingObserved"`
	Limit           string     `json:"limit"`
}

func projectVisibleBall(before, after game.Snapshot, known, conflicts map[game.Point]bool) *ballTransition {
	only := func(s game.Snapshot) (b game.VisibleTrap, ok bool) {
		for _, x := range s.Traps {
			if x.Type == "ball" {
				if ok {
					return game.VisibleTrap{}, false
				}
				b, ok = x, true
			}
		}
		return
	}
	b, ok := only(before)
	v, nextOK := only(after)
	if !ok || !nextOK || b.Position.Dist(v.Position) > game.BallSpeed {
		return nil
	}
	// Require observable endpoints in both frames; a disappearing ball at
	// the fog boundary is not evidence of movement.
	contains := func(ps []game.Point, q game.Point) bool {
		for _, p := range ps {
			if p == q {
				return true
			}
		}
		return false
	}
	if !contains(before.Cells, v.Position) || !contains(after.Cells, b.Position) {
		return nil
	}
	p, f := b.Position, b.Facing
	if d := f.Delta(); d == (game.Point{}) {
		return nil
	}
	if b.Active {
		// Same six-step rebound rule as arena.ballPath. Before each branch
		// distinguish a confirmed wall from absent evidence.
		open := func(q game.Point) (bool, bool) { o, k := known[q]; return o, k && !conflicts[q] }
		for range game.BallSpeed {
			d := f.Delta()
			q := p.Add(d)
			o, k := open(q)
			if !k {
				return nil
			}
			if !o {
				d = game.Point{-d[0], -d[1]}
				f = direction(d)
				q = p.Add(d)
				o, k = open(q)
				if !k {
					return nil
				}
				if !o {
					q = p
				}
			}
			p = q
		}
	}
	status := "conditional_match"
	if p != v.Position || f != v.Facing {
		status = "conditional_mismatch"
	}
	return &ballTransition{status, b.Active, p, v.Position, f, v.Facing, "reference_fixed_legacy_roll_no_stable_ball_id"}
}
