package strategy

import (
	"math"

	"datsescape/internal/game"
)

type patrolState struct {
	direction         int // +1 clockwise in screen coordinates
	anchor            game.Point
	turn, bypassUntil int
}

func angularGain(from, to, center game.Point, dir int) float64 {
	a, b := from.Sub(center), to.Sub(center)
	cross, dot := a[0]*b[1]-a[1]*b[0], a[0]*b[0]+a[1]*b[1]
	return float64(dir) * math.Atan2(float64(cross), float64(dot)) * radial(from, center)
}

func (d *dispatch) prepareHunter(j *job, escape bool) {
	m, w := j.mouse, d.w
	j.action, j.mode = d.defense(m, escape)
	j.target = m.Position
	if j.spawn {
		j.search.build(d.nav, m, localRadius, true, false, d.trailPenalty(m))
		return
	}
	threatened := w.DashDanger[m.Position] || w.DashNextSoft[m.Position] || w.BallDangerSoft[m.Position]
	if m.Pocket.Cheese > 0 && (m.HP <= 50 || m.HP <= 75 && threatened) && w.DashCellSafe(m, m.Position) {
		j.action, j.mode = game.MouseAction{Heal: max(1, j.action.Heal)}, "heal"
	}
	if j.mode != "" {
		return
	}
	r := &j.route.patrol
	if r.anchor == (game.Point{}) || angularGain(r.anchor, m.Position, d.nav.pinchCenter, r.direction) >= 3 {
		// Once past the obstruction, restore the normal radial preference.
		r.bypassUntil = 0
		r.turn, r.anchor = w.TurnNo, m.Position
	} else if w.TurnNo-r.turn >= 3 && w.TurnNo >= r.bypassUntil {
		r.bypassUntil = w.TurnNo + 6
		r.turn, r.anchor = w.TurnNo, m.Position
	}
	// Strict hazards across the whole local tree. Only a terminal probe may
	// be unknown. Prefer our own trails among equal-length paths.
	j.search.buildTree(d.nav, m, localRadius, true, false, true, 1)
}

func (d *dispatch) hunt() {
	d.result.Mice = make([]game.MouseAction, len(d.jobs))
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if j.spawn {
			d.move(i)
			continue
		}
		if j.mode == "" && m.Speed > 0 {
			j.target, j.mode = d.huntGoal(j)
			path := j.search.path(j.target, m.Speed)
			if d.safePath(j, path) {
				j.action.Path = path
			} else if !d.canSurviveHold(m) || d.w.BallDangerSoft[m.Position] {
				j.action.Path = d.escapePath(m, nil)
				j.mode, j.target = "escape", j.action.Landing(m.Position)
			}
		}
		j.action.ID = m.ID
		d.result.Mice[i] = j.action
		d.result.Goals[m.ID] = game.Goal{Mode: j.mode, Target: j.target}
		delete(d.ends, m.Position)
		d.ends[j.action.Landing(m.Position)] = m.ID
		d.reserveSoft(m.Position, j.action.Path)
	}
	if len(d.w.Enemy) > 0 {
		d.focusFire()
	}
}

// A squad can converge using shared vision. Only a mouse with personal
// visibility will be allowed to replace its approach with a strike.
func (d *dispatch) quarry(m game.Mouse) *game.EnemyMouse {
	var best *game.EnemyMouse
	score := math.MaxInt
	for k := range d.w.Enemy {
		e := &d.w.Enemy[k]
		dist := e.Position.Dist(m.Position)
		if e.HP <= 0 || e.ImmunityTurns > 2 || dist > 24 || radial(e.Position, d.nav.pinchCenter) < d.nav.pinchRadius-55 {
			continue
		}
		value := dist*3 + e.HP + 50*e.Equipment.Armor + 30*e.ImmunityTurns
		if value < score || value == score && e.ID < best.ID {
			score, best = value, e
		}
	}
	return best
}

func combatLoot(m game.Mouse, l game.Loot) int {
	switch {
	case l.Boots > 0 && m.Equipment.Boots == 0:
		return 4
	case l.Armor > 0 && m.Equipment.Armor == 0:
		return 3
	case l.Cheese > 0 && m.Pocket.Cheese < 2+2*min(1, m.Equipment.Belt):
		return 2
	case l.Cap > 0 && m.Equipment.Cap == 0:
		return 1
	}
	return 0
}

func (d *dispatch) huntGoal(j *job) (game.Point, string) {
	w, m, s, r := d.w, j.mouse, j.search, j.route.patrol
	center, radius := d.nav.pinchCenter, d.nav.pinchRadius
	bypass := w.TurnNo < r.bypassUntil
	wounded := m.HP <= 30 && m.Pocket.Cheese == 0
	e := d.quarry(m)
	best, mode, score := m.Position, "patrol", math.Inf(-1)
	// Carry forward the actual endpoint of the first command. This lets a
	// reachable corner beyond speed guide us around a wall without clipping it.
	var first [localSize]int32
	var loot []int32
	for _, slot := range s.order[1:s.count] {
		q, n := s.point(int(slot)), int(s.localDist[slot])
		first[slot] = slot
		if n > m.Speed {
			first[slot] = first[s.localParent[slot]]
		}
		at := first[slot]
		end := s.point(int(at))
		if !d.canLand(m, end) || w.Grid[end].Kind == game.Unknown && d.blockedFog(end) {
			continue
		}
		from := s.point(int(s.localParent[at]))
		var face game.Dir
		for _, dir := range game.Directions {
			if from.Add(dir.Delta()) == end {
				face = dir
				break
			}
		}
		damage := d.dashDamage(m, end, face)
		if damage >= m.HP || m.HP <= 50 && m.Equipment.Armor == 0 && d.softDash(m, end) {
			continue
		}
		depth := radius - radial(q, center)
		gain := angularGain(m.Position, q, center, r.direction)
		deviation := math.Max(0, math.Abs(depth-20)-2)
		value := gain - 1.6*deviation
		if bypass {
			value = gain - 0.12*deviation - 3*float64(min(5, j.route.sectorVisits[sector(q)]))
			// If the gap lies beyond the search horizon, prefer the inner
			// end of the wall until a forward route becomes visible. Scoring
			// just the path length makes the next turn reverse this step.
			if gain <= 0 {
				value -= 25 + math.Abs(55-depth)
			}
			if w.Grid[q].Kind == game.Unknown {
				value += 5
			}
		} else if radius-radial(m.Position, center) > 22 {
			// Also pull the actual prefix outwards when returning from a
			// detour. A far angular goal alone can keep a hunter too deep.
			value -= 1.5 * math.Max(0, radius-22-radial(end, center))
		}
		if depth > 55 {
			value -= 5 * (depth - 55)
		}
		if w.OwnSafe[end] {
			value += 0.6
		}
		value -= 0.07*s.trailCost[at] + float64(s.softSteps[at])*2
		goal := "patrol"
		if wounded {
			if e != nil {
				value += 3 * float64(end.Dist(e.Position))
			}
			if w.Loot[q].Cheese > 0 && !d.targets[q] {
				value = 500 - float64(n)
				goal = "seek cheese"
			}
		} else if e != nil && depth <= 55 && n <= m.Speed {
			dist := q.Dist(e.Position)
			delta, f := q.Sub(e.Position), e.Facing.Delta()
			side := delta[0]*f[0] + delta[1]*f[1]
			goal = "intercept"
			// Leave adjacent strike cells open for allies. Favor an approach
			// from behind and a final edge aligned with the next backstab.
			value = 500 - 5*math.Abs(float64(dist-3)) - float64(side)
			if e.ImmunityTurns > 0 {
				goal = "shadow"
				value = 500 - 8*math.Abs(float64(dist-8)) - float64(side)
			}
			if face == e.Facing {
				value += 3
			}
		} else if depth <= 55 && n <= m.Speed && damage == 0 && !d.softDash(m, end) && !d.targets[q] {
			if l, ok := w.Loot[q]; ok && w.TurnNo-l.LastSeenTurn <= d.cfg.LootMaxAge && combatLoot(m, l) > 0 && w.BagBlocked[m.ID][q] != m.InventorySig() {
				loot = append(loot, slot)
			}
		}
		value -= float64(damage) * 2
		if d.softDash(m, end) {
			value -= 25
		}
		if value > score {
			best, mode, score = q, goal, value
		}
	}
	if mode == "patrol" && len(loot) > 0 && !wounded {
		// Measure the extra steps to rejoin the planned patrol through the
		// actual maze. Manhattan distance underestimates hooks behind walls.
		via := m
		via.Position = best
		d.bypass.buildTree(d.nav, via, localRadius, false, false, true)
		rank, extra := 0, 7
		for _, slot := range loot {
			q := s.point(int(slot))
			back := d.bypass.steps(q)
			detour := int(s.localDist[slot]) + back - s.steps(via.Position)
			v := combatLoot(m, w.Loot[q])
			if back >= 0 && detour <= 6 && (v > rank || v == rank && detour < extra) {
				best, mode, rank, extra = q, "combat loot", v, detour
			}
		}
	}
	if mode == "combat loot" || mode == "seek cheese" {
		d.targets[best] = true
	}
	return best, mode
}
