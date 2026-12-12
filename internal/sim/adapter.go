package sim

import (
	"context"
	"encoding/json"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/rules"
	controlrules "datsescape/internal/sim/v11/rules"
	controlplanner "datsescape/internal/sim/v11/strategy"
	controlworld "datsescape/internal/sim/v11/world"
	"datsescape/internal/strategy"
	"datsescape/internal/world"
)

// Snapshot gathers the union of personal views. Only the sight of the observing
// mouse contributes its ID to seenBy. Stationary traps stay hidden until fired.
func (e *Engine) Snapshot(ti int) game.Snapshot {
	t := &e.teams[ti]
	s := game.Snapshot{RoundID: e.roundID, Size: &[2]int{e.board.size, e.board.size}, TurnNo: e.turn, NextTurnIn: tick.Seconds(), Mice: []game.Mouse{}, Moves: t.moves, TrapEvents: t.events}
	seen := make(map[point]bool)
	var cells []point
	observers := make([][]string, len(e.units))
	for _, u := range e.units[ti*squad : (ti+1)*squad] {
		if !u.live {
			continue
		}
		s.Mice = append(s.Mice, u.Mouse)
		var view []point
		if ti < e.our || e.board.finals {
			view = e.vision(u.Mouse)
		} else {
			for dy := -rivalSight; dy <= rivalSight; dy++ {
				for dx := -rivalSight; dx <= rivalSight; dx++ {
					p := u.Position.Add(point{dx, dy})
					if e.board.inSquare(p) && e.localSight(u.Mouse, p) {
						view = append(view, p)
					}
				}
			}
		}
		for _, p := range view {
			if !seen[p] {
				seen[p] = true
				cells = append(cells, p)
			}
			if j, ok := e.occ[p]; ok && e.units[j].team != ti {
				observers[j] = append(observers[j], u.ID)
			}
		}
	}
	slices.SortFunc(cells, comparePoint)
	for _, p := range cells {
		if !e.board.open(p) {
			s.Walls = append(s.Walls, p)
			continue
		}
		s.Cells = append(s.Cells, p)
		if e.board.exit(p) {
			s.EvacuationCells = append(s.EvacuationCells, p)
		}
		if v, ok := e.board.loose[p]; ok {
			for range v.Coins {
				s.Coins = append(s.Coins, game.LootStack{p[0], p[1], 1})
			}
			for range v.Cheese {
				s.Cheese = append(s.Cheese, game.LootStack{p[0], p[1], 1})
			}
			if v.Boots > 0 {
				s.Boots = append(s.Boots, p)
			}
			if v.Belt > 0 {
				s.Belts = append(s.Belts, p)
			}
			if v.Armor > 0 {
				s.Armors = append(s.Armors, p)
			}
			if v.Cap > 0 {
				s.Caps = append(s.Caps, p)
			}
		}
		for _, b := range e.board.bags[p] {
			v := game.LootBag{Position: p}
			reveal := b.owner == ti
			if e.board.finals {
				// Contents are local to the observer's team, not to the
				// original owner. A dropped bag stays a marker at a distance.
				j, occupied := e.occ[p]
				reveal = occupied && e.units[j].live && e.units[j].team == ti
			}
			if reveal {
				v.Coins, v.Cheese = b.Coins, b.Cheese
				v.Boots, v.Belt, v.Armor, v.Cap = b.Boots, b.Belt, b.Armor, b.Cap
			}
			s.Bags = append(s.Bags, v)
		}
	}
	for i, ids := range observers {
		if len(ids) > 0 {
			u := e.units[i]
			s.Enemy = append(s.Enemy, game.EnemyMouse{Mouse: u.Mouse, TeamID: e.teams[u.team].Name, SeenBy: ids, Walked: u.walked})
		}
	}
	for _, b := range e.board.balls {
		if seen[b.pos] {
			s.Traps = append(s.Traps, game.VisibleTrap{Position: b.pos, Facing: b.facing, Type: "ball", Active: e.turn >= b.again})
		}
	}
	return s
}

type controlBot struct {
	tracker controlworld.Tracker
	planner controlplanner.Planner
}

type bot struct {
	control              *controlBot
	pendingLogs, preLogs bool
	cfg                  game.Config
	tracker              world.Tracker
	planner              strategy.Planner
}

// Baseline priors describe the 911 map. Scale them on other synthetic boards,
// retaining deliberately different A/B config values and an explicit nil prior.
func boardConfig(cfg game.Config, diameter int) game.Config {
	base := game.DefaultConfig()
	if cfg.PriorCenter != nil && *cfg.PriorCenter == *base.PriorCenter {
		c := point{diameter / 2, diameter / 2}
		cfg.PriorCenter = &c
	}
	if cfg.InitialRadius == base.InitialRadius {
		cfg.InitialRadius *= float64(diameter/2) / 455
	}
	return cfg
}
func (b *bot) decide(ctx context.Context, e *Engine, ti int, s game.Snapshot) (game.TickDecision, []string, bool) {
	now, end := virtualTime(e.turn), virtualTime(e.last+1)
	postTrigger := slices.ContainsFunc(s.Moves, game.MoveNeedsLogs)
	logs := e.teams[ti].logs
	b.preLogs = false
	if c := b.control; c != nil {
		want := c.tracker.Update(s, now, end, b.cfg) || b.pendingLogs || postTrigger
		d, notes := controlrules.ValidateAndSanitize(&c.tracker.World, c.planner.Decide(ctx, &c.tracker.World, b.cfg))
		c.tracker.Remember(d.Command)
		if want {
			c.tracker.ApplyLogs(logs)
		}
		b.pendingLogs = c.tracker.PendingDisappearances() > 0
		return d, notes, want
	}
	b.preLogs = game.EarlyLogs(b.tracker.World.Snapshot, s)
	want := b.tracker.Update(s, now, end, b.cfg) || b.pendingLogs || postTrigger || b.preLogs
	if b.preLogs {
		b.tracker.ApplyLogs(logs)
	}
	d, notes := rules.ValidateAndSanitize(&b.tracker.World, b.planner.Decide(ctx, &b.tracker.World, b.cfg))
	b.tracker.Remember(d.Command)
	if want && !b.preLogs {
		b.tracker.ApplyLogs(logs)
	}
	b.pendingLogs = b.tracker.PendingDisappearances() > 0
	return d, notes, want
}

type arenaWire struct {
	game.Snapshot
	Coins  []point `json:"coins"`
	Cheese []point `json:"cheese"`
}

func wireArena(s game.Snapshot) arenaWire {
	pairs := func(stacks []game.LootStack) []point {
		if stacks == nil {
			return nil
		}
		p := make([]point, len(stacks))
		for i, v := range stacks {
			p[i] = point{v[0], v[1]}
		}
		return p
	}
	return arenaWire{s, pairs(s.Coins), pairs(s.Cheese)}
}
func wireHardArena(s game.Snapshot) any {
	type trap struct {
		Position point    `json:"position"`
		Facing   game.Dir `json:"facing"`
		Type     string   `json:"type"`
		Active   *bool    `json:"active,omitempty"`
	}
	var traps []trap
	for _, t := range s.Traps {
		w := trap{Position: t.Position, Facing: t.Facing, Type: t.Type}
		if !t.Active || t.Type != "ball" {
			active := t.Active
			w.Active = &active
		}
		traps = append(traps, w)
	}
	// Embed the original wire shape (legacy snapshots use pair loot stacks)
	// while overriding only trap encoding in the hard export.
	return struct {
		arenaWire
		Traps []trap `json:"traps"`
	}{wireArena(s), traps}
}

func writeExchange(enc *json.Encoder, s game.Snapshot, kind string, req, resp any, debug *record.Debug) error {
	rawReq, err := json.Marshal(req)
	if err != nil {
		return err
	}
	rawResp, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return enc.Encode(record.Entry{TS: virtualTime(s.TurnNo), Kind: kind, RoundID: s.RoundID, TurnNo: s.TurnNo, HTTPStatus: 200,
		RawReq: rawReq, RawResp: rawResp, UnknownKeys: []string{}, Debug: debug})
}
func recordTurn(enc *json.Encoder, s game.Snapshot, d game.TickDecision, notes []string, b *bot, t *team, wantLogs bool, hard ...bool) error {
	var snapshot any = wireArena(s)
	if len(hard) != 0 && hard[0] {
		snapshot = wireHardArena(s)
	}
	if err := writeExchange(enc, s, "arena", nil, snapshot, nil); err != nil {
		return err
	}
	if wantLogs && b.preLogs {
		if err := writeExchange(enc, s, "logs", nil, t.logs, nil); err != nil {
			return err
		}
	}
	if err := writeExchange(enc, s, "move", d.Command, struct {
		Code int `json:"code"`
	}{}, nil); err != nil {
		return err
	}
	if wantLogs && !b.preLogs {
		if err := writeExchange(enc, s, "logs", nil, t.logs, nil); err != nil {
			return err
		}
	}
	debug := record.Debug{Goals: d.Goals, Warnings: notes}
	if b != nil {
		w := &b.tracker.World
		debug.Spawns = b.tracker.Spawns
		if b.control != nil {
			w, debug.Spawns = &b.control.tracker.World, b.control.tracker.Spawns
		}
		debug.Estimate = w.Estimate
		debug.Confirmed = w.Confirmed
		debug.Candidates = w.Candidates
		debug.Expedition = w.Expedition
	}
	return writeExchange(enc, s, "tick_summary", nil, nil, &debug)
}
