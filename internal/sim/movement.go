package sim

import (
	"slices"

	"datsescape/internal/game"
)

type contest struct{ min, tied, total int }

func endpoint(u unit, p *intent) point {
	if len(p.path) > 0 {
		return p.path[len(p.path)-1]
	}
	return u.Position
}

// Each pass reads one set of endpoints, then shortens every losing route.
// Total route length strictly decreases whenever a conflict survives.
func (e *Engine) resolve(plans []intent) {
	if e.board.real != nil {
		e.resolveReal(plans)
		return
	}
	groups := make(map[point]contest, len(plans))
	for {
		clear(groups)
		conflict := false
		for i, u := range e.units {
			if !u.live {
				continue
			}
			p := &plans[i]
			q := endpoint(u, p)
			g := groups[q]
			n := len(p.path)
			switch {
			case g.total == 0 || n < g.min:
				g.min, g.tied = n, 1
			case n == g.min:
				g.tied++
			}
			g.total++
			groups[q] = g
			conflict = conflict || g.total > 1
		}
		if !conflict {
			return
		}
		for i, u := range e.units {
			p := &plans[i]
			n := len(p.path)
			if !u.live || n == 0 {
				continue
			}
			g := groups[endpoint(u, p)]
			if g.total > 1 && (g.tied > 1 || n > g.min) {
				p.path = p.path[:n-1]
				p.reason = "collision"
			}
		}
	}
}

// Keep the unique winners from earlier passes. Only shortened routes
// need to bid again. This bounds the number of bids by live mice plus
// their total path length, even for a queue backing up through a door.
func (e *Engine) resolveReal(plans []intent) {
	type bid struct {
		unit int
		tied bool
	}
	winners := make(map[point]bid, len(plans))
	pending := make([]int, 0, len(plans))
	losers := make([]int, 0, len(plans))
	for i := range e.units {
		if e.units[i].live {
			pending = append(pending, i)
		}
	}
	for len(pending) > 0 {
		for _, i := range pending {
			q := endpoint(e.units[i], &plans[i])
			w, found := winners[q]
			if !found {
				winners[q] = bid{unit: i}
				continue
			}
			delta := len(plans[i].path) - len(plans[w.unit].path)
			if delta <= 0 && !w.tied {
				losers = append(losers, w.unit)
			}
			if delta >= 0 {
				losers = append(losers, i)
			}
			if delta < 0 {
				winners[q] = bid{unit: i}
			} else if delta == 0 {
				// Retain the tied length until all bids in this pass arrive.
				winners[q] = bid{unit: w.unit, tied: true}
			}
		}
		for _, i := range losers {
			p := &plans[i]
			q := endpoint(e.units[i], p)
			if w := winners[q]; w.tied && w.unit == i {
				delete(winners, q)
			}
			// Initial positions are distinct: a zero-step bid always wins.
			p.path = p.path[:len(p.path)-1]
			p.reason = "collision"
		}
		pending, losers = losers, pending[:0]
	}
}

func (e *Engine) movement(plans []intent, dash bool) {
	moving := false
	for i := range plans {
		p := &plans[i]
		u := &e.units[i]
		p.path = nil
		if !u.live {
			continue
		}
		path := p.a.Path
		if dash {
			if p.action != "dash" {
				continue
			}
			u.ImmunityTurns = 0
			u.DashCooldown = 4
			if p.a.Boost {
				u.Pocket.Cheese--
			}
			p.dashed = true
			path = path[:len(path)-1]
		} else if p.action != "move" {
			continue
		}
		if p.stopped {
			continue
		}
		prev := u.Position
		for j, q := range path {
			if reason := e.board.obstacle(prev, q); reason != "" {
				p.reason = reason
				if e.board.hard && reason == "spawn" {
					p.spawnBlock = q
				}
				break
			}
			p.path = path[:j+1]
			prev = q
			if _, ok := e.activeTrap(q); ok {
				break
			}
		}
		moving = moving || len(p.path) > 0
	}
	if !moving {
		return
	}
	e.resolve(plans)
	for i, p := range plans {
		if len(p.path) > 0 {
			delete(e.occ, e.units[i].Position)
		}
	}
	for i := range plans {
		p := &plans[i]
		u := &e.units[i]
		n := len(p.path)
		if n == 0 {
			continue
		}
		end := p.path[n-1]
		if !dash {
			prev := u.Position
			if n > 1 {
				prev = p.path[n-2]
			}
			u.Facing = direction(end.Sub(prev))
		}
		if e.board.spawn(u.Position) != 0 && e.board.spawn(end) == 0 && !dash {
			u.ImmunityTurns = 5
			if e.board.seven {
				u.ImmunityTurns = e.rules.SpawnImmunity
			} else if e.board.hard {
				u.ImmunityTurns = 4
			}
			p.leftSpawn = true
		}
		u.Position = end
		e.occ[end] = i
		if !e.board.hard || dash {
			e.teams[u.team].Steps += n
		}
		p.steps = n
		p.trace = append(p.trace, p.path...)
	}
	// All resolved destinations are occupied before any teleport chooses a landing.
	for i := range plans {
		if len(plans[i].path) > 0 && (!e.board.hard || dash) {
			e.fire(i, &plans[i])
		}
	}
}

func dashDamage(attackerFacing, victimFacing game.Dir) int {
	switch {
	case attackerFacing == victimFacing:
		return 50
	case attackerFacing.Delta().Add(victimFacing.Delta()) == (point{}):
		return 20
	default:
		return 30
	}
}

func (e *Engine) strike(plans []intent) {
	type hit struct{ attacker, damage int }
	hits := make([][]hit, len(plans))
	for i, p := range plans {
		u := &e.units[i]
		if !u.live || !p.dashed || p.stopped {
			continue
		}
		j := p.target
		v := e.units[j]
		if !v.live || v.ImmunityTurns > 0 {
			continue
		}
		to := v.Position
		if plans[j].dashed && plans[j].steps > 0 {
			if !e.rules.DashHitsDashedTarget {
				continue
			}
			to = plans[j].start
		}
		if u.Position.Add(p.facing.Delta()) != to {
			continue
		}
		hits[j] = append(hits[j], hit{i, dashDamage(p.facing, v.Facing)})
	}
	// One sparse accumulator per phase. Only participating teams can
	// win a positive hit, so updating every team per victim is unnecessary.
	byTeam := make([]int, len(e.teams))
	var attackers []int
	for j, incoming := range hits {
		if len(incoming) == 0 {
			continue
		}
		u := &e.units[j]
		for _, ti := range attackers {
			byTeam[ti] = 0
		}
		attackers = attackers[:0]
		total := 0
		for _, h := range incoming {
			if u.Equipment.Armor > 0 {
				u.Equipment.Armor = 0
				continue
			}
			total += h.damage
			ti := e.units[h.attacker].team
			if byTeam[ti] == 0 {
				attackers = append(attackers, ti)
			}
			byTeam[ti] += h.damage
		}
		if total == 0 {
			continue
		}
		e.log(j, "was hit in the dash, damage %d (HP %d/100)", total, max(0, u.HP-total))
		e.damage(j, total, "enemy")
		if u.live {
			continue
		}
		best, winner := 0, -1
		for _, team := range attackers {
			damage := byTeam[team]
			switch {
			case damage > best:
				best, winner = damage, team
			case damage == best:
				winner = -1
			}
		}
		if winner >= 0 {
			e.teams[winner].Score++
			e.teams[winner].Kills++
		}
	}
}

// A ball travels all six substeps. A shared vertex on either sweep also
// covers both endpoints of an edge traversed in opposite directions.
func (a *arena) ballPath(b ball) ([game.BallSpeed + 1]point, game.Dir) {
	var path [game.BallSpeed + 1]point
	path[0] = b.pos
	for j := 1; j < len(path); j++ {
		d := b.facing.Delta()
		q := b.pos.Add(d)
		if !a.open(q) {
			d = point{-d[0], -d[1]}
			b.facing = direction(d)
			q = b.pos.Add(d)
			if !a.open(q) {
				q = b.pos
			}
		}
		path[j] = q
		b.pos = q
	}
	return path, b.facing
}
func (e *Engine) roll(plans []intent) {
	if len(e.board.balls) == 0 {
		return
	}
	forecast := e.forecast()
	paths := make(map[int][]int)
	for i, p := range plans {
		if !e.units[i].live || len(p.trace) == 1 && !e.rules.BallHitsStationary {
			continue
		}
		trace := p.trace
		if len(trace) > 1 {
			trace = trace[1:]
		}
		for _, q := range trace {
			cell := e.board.index(q)
			if forecast.full.has(cell) {
				paths[cell] = append(paths[cell], i)
			}
		}
	}
	touched := make([]int, len(plans))
	pass := 0
	for n := range e.board.balls {
		b := &e.board.balls[n]
		if e.turn < b.again {
			continue
		}
		v := &forecast.flights[n]
		b.pos, b.facing = v.path[game.BallSpeed], v.facing
		if len(paths) == 0 {
			continue
		}
		game.BallLegs(v.path[:], func(leg []point) {
			pass++
			for _, q := range leg {
				for _, i := range paths[e.board.index(q)] {
					u := &e.units[i]
					if !u.live || touched[i] == pass {
						continue
					}
					touched[i] = pass
					b.again = e.turn + 1 + e.rules.BallDisarmTurns
					damage := 75
					if u.Equipment.Cap > 0 {
						u.Equipment.Cap = 0
						damage = 0
					}
					t := &e.teams[u.team]
					if !e.board.live {
						t.events = append(t.events, game.TrapEvent{MouseID: u.ID, Position: q, Type: "ball"})
					}
					if damage >= u.HP && e.board.live {
						plans[i].reason = "trap"
					}
					e.log(i, "hit by rolling ball, damage %d (HP %d/100)", damage, max(0, u.HP-damage))
					e.damage(i, damage, "ball")
				}
			}
		})
	}
}

// Hard uses the same six-step ball trajectories and the same swept-collision
// approximation as live. Order contacts by the mouse's route, not by ball
// iteration: 18531 T643 shows a ball hit before a lethal endpoint hatch.
// Each bounce leg can hit once. Exact relative sub-tick timing isn't observed.
func (e *Engine) rollHard(plans []intent) {
	type visit struct{ unit, step int }
	type impact struct{ ball, step int }
	var hits [][]impact
	if len(e.board.balls) > 0 {
		forecast := e.forecast()
		paths := make(map[int][]visit)
		hits = make([][]impact, len(plans))
		for i, p := range plans {
			if !e.units[i].live || len(p.trace) == 1 && !e.rules.BallHitsStationary {
				continue
			}
			for step := min(1, len(p.trace)-1); step < len(p.trace); step++ {
				cell := e.board.index(p.trace[step])
				if forecast.full.has(cell) {
					paths[cell] = append(paths[cell], visit{i, step})
				}
			}
		}
		earliest := make([]int, len(plans))
		matched := make([]int, 0, e.squadSize)
		for n := range e.board.balls {
			b := &e.board.balls[n]
			if e.turn < b.again {
				continue
			}
			v := &forecast.flights[n]
			b.pos, b.facing = v.path[game.BallSpeed], v.facing
			if len(paths) == 0 {
				continue
			}
			slot := 0
			game.BallLegs(v.path[:], func(leg []point) {
				for _, q := range leg {
					// Only the initial departure is free on an explicit stationary
					// heal (18545 T315, 18546 T535). A return still hits normally.
					departing := e.board.seven && slot == 0 && v.path[0] != v.path[1]
					slot++
					for _, ref := range paths[e.board.index(q)] {
						if departing && ref.step == 0 && plans[ref.unit].action == "heal" {
							continue
						}
						k := earliest[ref.unit]
						if k == 0 {
							matched = append(matched, ref.unit)
						}
						if k == 0 || ref.step+1 < k {
							earliest[ref.unit] = ref.step + 1
						}
					}
				}
				for _, i := range matched {
					hits[i] = append(hits[i], impact{n, earliest[i] - 1})
					earliest[i] = 0
				}
				matched = matched[:0]
			})
		}
	}
	for i := range plans {
		p, u := &plans[i], &e.units[i]
		ordinary := p.action == "move" && p.steps > 0
		if hits != nil {
			slices.SortStableFunc(hits[i], func(a, b impact) int { return a.step - b.step })
			for _, hit := range hits[i] {
				b := &e.board.balls[hit.ball]
				if counters := e.teams[u.team].Triggers; counters != nil {
					counters.Ball++
				}
				b.again = e.turn + 1 + e.rules.BallDisarmTurns
				damage := 75
				if u.Equipment.Cap > 0 {
					u.Equipment.Cap = 0
					damage = 0
				}
				if damage >= u.HP {
					p.reason = "trap"
					if ordinary {
						// Its reservation is the predicted endpoint. Do not
						// remove a different mouse from the impact tile.
						delete(e.occ, u.Position)
						u.Position = p.trace[hit.step]
						p.trace = p.trace[:hit.step+1]
						p.steps = hit.step
					}
				}
				e.log(i, "hit by rolling ball, damage %d (HP %d/100)", damage, max(0, u.HP-damage))
				e.damage(i, damage, "ball")
				if !u.live {
					break
				}
			}
		}
		if ordinary {
			e.teams[u.team].Steps += p.steps
			if u.live {
				e.fire(i, p)
			}
		}
	}
}

func (e *Engine) wear(m *game.Mouse, inv *game.Inventory) {
	for _, pair := range [4][2]*int{{&m.Equipment.Boots, &inv.Boots}, {&m.Equipment.Belt, &inv.Belt}, {&m.Equipment.Armor, &inv.Armor}, {&m.Equipment.Cap, &inv.Cap}} {
		if *pair[0] == 0 && *pair[1] > 0 {
			*pair[0] = 1
			*pair[1]--
		}
	}
	m.Speed = e.baseSpeed() + 2*m.Equipment.Boots
}
func (e *Engine) transfer(m *game.Mouse, inv *game.Inventory) {
	e.wear(m, inv)
	c := min(5+2*m.Equipment.Belt-m.Pocket.Coins, inv.Coins)
	h := min(2+2*m.Equipment.Belt-m.Pocket.Cheese, inv.Cheese)
	m.Pocket.Coins += c
	inv.Coins -= c
	m.Pocket.Cheese += h
	inv.Cheese -= h
}
func (e *Engine) pickup(u *unit) {
	p := u.Position
	coins := u.Pocket.Coins
	bags := e.board.bags[p]
	// Fit equipment first: a belt in one bag also creates room for loose
	// coins and cheese on this endpoint and for the contents of other bags.
	if e.rules.PartialBagPickup {
		for i := range bags {
			e.wear(&u.Mouse, &bags[i].Inventory)
		}
	}
	if inv, ok := e.board.loose[p]; ok {
		before := inv
		e.transfer(&u.Mouse, &inv)
		e.pending[0] += before.Coins - inv.Coins
		e.pending[1] += before.Cheese - inv.Cheese
		if inv == (game.Inventory{}) {
			delete(e.board.loose, p)
		} else {
			e.board.loose[p] = inv
		}
	}
	left := bags[:0]
	for _, b := range bags {
		next, remain := u.Mouse, b.Inventory
		e.transfer(&next, &remain)
		if !e.rules.PartialBagPickup && remain != (game.Inventory{}) {
			left = append(left, b)
			continue
		}
		u.Mouse, b.Inventory = next, remain
		if remain != (game.Inventory{}) {
			left = append(left, b)
		} else if b.generated {
			e.pending[2]++
		}
	}
	if len(left) > 0 {
		e.board.bags[p] = left
	} else if len(bags) > 0 {
		delete(e.board.bags, p)
	}
	e.teams[u.team].PickedCoins += u.Pocket.Coins - coins
}
func (e *Engine) restock() {
	supply := &e.board.supply
	if e.board.real == nil && len(supply[2]) == 0 {
		return
	}
	for kind, n := range e.pending {
		for range n {
			pool := supply[2]
			if e.board.real != nil {
				pool = e.board.real.replacement(kind, e.resources)
				if len(pool) == 0 {
					continue
				}
			} else if kind < 2 && e.board.finals {
				// Select a band by total mass, then a uniform eligible cell
				// within it. Gear is not part of the loose-loot calibration.
				weight := [2]float64{finalsCoinWeight, finalsCheeseWeight}[kind]
				inner := float64(len(supply[0]))
				if e.resources.Float64()*(inner+weight*float64(len(supply[1]))) < inner {
					pool = supply[0]
				} else {
					pool = supply[1]
				}
			} else if kind < 2 && !e.board.hard {
				weight := 24 * len(supply[0])
				if e.resources.IntN(weight+len(supply[1])) < weight {
					pool = supply[0]
				} else {
					pool = supply[1]
				}
			}
			p := pool[e.resources.IntN(len(pool))]
			if _, used := e.occ[p]; used {
				continue
			}
			v := e.board.loose[p]
			switch kind {
			case 0:
				if v.Coins > 0 {
					continue
				}
				v.Coins = 1
				e.board.loose[p] = v
			case 1:
				if v.Cheese > 0 {
					continue
				}
				v.Cheese = 1
				e.board.loose[p] = v
			case 2:
				if len(e.board.bags[p]) > 0 {
					continue
				}
				e.board.bags[p] = []bag{gearBag(e.resources)}
			}
			e.pending[kind]--
		}
	}
}
func (e *Engine) finish(plans []intent) {
	active := make([]int, len(e.teams))
	for i := range plans {
		p := &plans[i]
		if !p.active {
			continue
		}
		u := &e.units[i]
		t := &e.teams[u.team]
		if e.board.hard {
			if p.reason == "spawn" {
				e.log(i, "move truncated at %v: cannot enter respawn room %d from the maze (%d/%d steps)", p.spawnBlock, e.board.spawn(p.spawnBlock), p.steps, len(p.a.Path))
			}
		}
		if u.live {
			e.pickup(u)
			if e.board.exit(u.Position) {
				e.remove(i, "evacuated")
			} else {
				active[u.team]++
			}
		} else if p.reason != "recalled" && !(e.board.live && p.reason == "trap") {
			p.reason = "dead"
		}
		if p.reason == "wall" {
			t.WallStops++
		}
		pos, alive := u.Position, u.live
		t.moves = append(t.moves, game.MoveResult{MouseID: u.ID, Action: p.action, Alive: &alive, Completed: p.reason == "", Position: &pos, Facing: u.Facing, Reason: p.reason, Requested: len(p.a.Path), Steps: p.steps})
		if !p.leftSpawn {
			u.ImmunityTurns = max(0, u.ImmunityTurns-1)
		}
		u.DashCooldown = max(0, u.DashCooldown-1)
		u.walked = slices.Clone(p.trace[max(1, len(p.trace)-4):])
		if e.turn == e.last {
			u.Pocket.Coins = 0
		}
	}
	for ti := range e.teams {
		t := &e.teams[ti]
		if t.start > 0 && (active[ti] == 0 || e.turn == e.last) {
			t.Score -= (t.Score*t.tripLoss + 199) / 200
			t.tripLoss = 0
			if active[ti] == 0 {
				t.Trips++
				t.TripTurns += e.turn - t.start + 1
				t.respawn = e.turn + 6
			}
			t.start = 0
		}
		if e.turn < e.last && t.respawn > 0 && e.turn+1 >= t.respawn {
			e.spawnTeam(ti, e.turn+1)
		}
	}
	e.restock()
}
