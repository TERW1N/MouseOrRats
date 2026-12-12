package strategy

import (
	"cmp"
	"math"
	"slices"

	"datsescape/internal/game"
)

// RelayStats counts individual assignments, never ticks spent in a role.
// Transfers are a subset of Ring. Arrivals require a subsequent observation.
type RelayStats struct{ Direct, Ring, Transfers, Arrivals, Probes int }

func (p *Planner) RelayStats() RelayStats { return p.relay.stats }

type relayPlan struct {
	relayTarget
	field                            relayField
	candidates                       map[game.Point]bool
	sources, band                    []int32
	center, origin                   game.Point
	version, builtVersion, obstacles uint64
	built, stride                    int
	stats                            RelayStats
}

type relayRun struct {
	active, sprint, attempt   bool
	turn, until, misses, idle int
	anchor, best              game.Point
}

func (a *relayRun) stop(turn int) { *a = relayRun{until: turn + 15} }

func (p *Planner) prepareRelay(w *game.World, c game.Config) {
	r := &p.relay
	enabled := c.EnableRelay && c.CombatMode != game.CombatRingHunter && len(w.Confirmed) == 0
	if !enabled || p.round != w.RoundID || p.trip != w.Expedition.Number || len(w.Mice) == 0 || r.ring && !c.EnableRingRelay {
		if r.candidates != nil {
			for _, route := range p.routes {
				route.relay = relayRun{}
			}
			r.relayTarget = relayTarget{}
			if !enabled || p.round != w.RoundID {
				r.candidates = nil
			}
		}
	}
	if enabled && len(w.Mice) > 0 {
		center, _ := navigationArea(w, c)
		r.survey(w, center)
	}
}

func relayHazards(w *game.World) uint64 {
	var h uint64
	for q, t := range w.TrapsKnown {
		if t.Type == "teleport" || t.Type == "hatch" {
			h += hashPoint(hashOffset, q)
		}
	}
	for q := range w.TempTrapCaution {
		if w.CautionAt(q) {
			h += hashPoint(hashOffset, q)
		}
	}
	return h
}

func (r *relayPlan) build(n *FlatNav, h uint64) {
	r.field.flood(n, []int32{int32(n.index(r.goal))}, relayHorizon)
	r.built, r.builtVersion, r.obstacles = n.world.TurnNo, n.version, h
	r.origin, r.stride = n.origin, n.stride
}

func (r *relayPlan) distance(n *FlatNav, q game.Point, sprint bool) int {
	if !sprint {
		return r.field.steps(n.index(q))
	}
	shaft := r.field.steps(n.index(r.entry))
	if shaft < 0 {
		return -1
	}
	return n.ringArc(q, r.entry) + shaft
}

// Compare the current and previous positions on the SAME field, even if
// a newly observed shortcut changed its distances. An accepted dash,
// defence, missing frame or forced ball bypass isn't a failed walk.
func (a *relayRun) progress(d *dispatch, j *job, r *relayPlan) bool {
	m, w := j.mouse, d.w
	if w.TurnNo == a.turn {
		return true
	}
	cmd := w.LastAccepted
	prev, attempt := a.turn, a.attempt
	a.attempt, a.turn = false, w.TurnNo
	if prev+1 != w.TurnNo || cmd.TurnNo != prev || cmd.RoundID != w.RoundID {
		return true
	}
	k := slices.IndexFunc(cmd.Mice, func(x game.MouseAction) bool { return x.ID == m.ID })
	if k < 0 {
		return true
	}
	action := cmd.Mice[k]
	metric := func(q game.Point) int { return r.distance(d.nav, q, a.sprint) }
	now, best, start := metric(m.Position), metric(a.best), metric(a.anchor)
	if best < 0 || start < 0 {
		a.best, a.anchor = m.Position, m.Position
		a.idle, a.misses = 0, 0
		return true
	}
	a.idle++
	if now < best {
		a.best, a.idle = m.Position, 0
	}
	if a.sprint {
		return a.idle < 6
	}
	if attempt && len(action.Path) > 0 && action.Target == "" {
		a.misses++
	}
	if start-now >= 4 {
		a.anchor, a.misses = m.Position, 0
	}
	return a.misses < 3 && a.idle < 8
}

func (d *dispatch) recruitRelay(r *relayPlan) {
	if len(d.jobs) <= 3 || len(r.candidates) == 0 {
		return
	}
	var buf [8]int
	eligible := buf[:0]
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if j.mode != "" || j.spawn || m.Speed <= 0 || m.Pocket.Coins > 2 || m.HP < 75 && m.Equipment.Cap == 0 || j.route.relay.until > d.w.TurnNo ||
			m.ImmunityTurns == 0 && d.w.MouseSpawn[m.ID] != game.SpawnOutside || relayObstacle(d.w, m.Position) || d.w.Grid[m.Position].Kind != game.Floor {
			continue
		}
		eligible = append(eligible, i)
	}
	if len(eligible) < 2 {
		return
	}
	r.relayTarget = r.selectTarget(d, eligible)
	if !r.valid {
		return
	}
	n := d.nav
	r.build(n, relayHazards(d.w))
	rad := radial(r.goal, n.center)
	type recruit struct {
		index, steps int
		sprint       bool
	}
	var choices [8]recruit
	list := choices[:0]
	for _, i := range eligible {
		m := d.jobs[i].mouse
		if radial(m.Position, n.center) <= rad {
			continue
		}
		steps := r.distance(n, m.Position, false)
		sprint := steps < 0
		if sprint {
			arc := n.ringArc(m.Position, r.entry)
			if !r.ring || arc > d.cfg.RelayRingArc || arc <= m.Speed || radial(m.Position, n.center) <= n.pinchRadius-45 {
				continue
			}
			steps = r.distance(n, m.Position, true)
		} else if steps > relayLimit(rad) {
			continue
		}
		if relayTime(steps, m.Speed, d.w.TurnsRemaining()) {
			list = append(list, recruit{i, steps, sprint})
		}
	}
	slices.SortFunc(list, func(a, b recruit) int {
		return cmp.Or(cmp.Compare(a.steps, b.steps), cmp.Compare(d.jobs[a.index].mouse.ID, d.jobs[b.index].mouse.ID))
	})
	limit := min(3, len(list)/2)
	if limit == 0 {
		r.valid = false
		return
	}
	for _, choice := range list[:limit] {
		j := &d.jobs[choice.index]
		q := j.mouse.Position
		j.route.relay = relayRun{active: true, sprint: choice.sprint, anchor: q, best: q, turn: d.w.TurnNo}
		j.route.endEscape()
		j.route.macroPath = nil
		j.route.anchored = false
		if choice.sprint {
			r.stats.Ring++
		} else {
			r.stats.Direct++
		}
	}
}

func (d *dispatch) assignRelay(r *relayPlan) {
	w, n := d.w, d.nav
	active := false
	for i := range d.jobs {
		active = active || d.jobs[i].route.relay.active
	}
	if !active {
		r.valid = false
		d.recruitRelay(r)
	} else if r.valid {
		h := relayHazards(w)
		if r.builtVersion != n.version || r.obstacles != h || w.TurnNo-r.built >= 8 || r.stride != n.stride || r.origin != n.origin {
			r.build(n, h)
		}
	}
	if !r.valid {
		return
	}
	probe, open := n.relayFront(n.index(r.goal))
	for i := range d.jobs {
		j := &d.jobs[i]
		a, m := &j.route.relay, j.mouse
		if !a.active {
			continue
		}
		if m.Position == r.goal {
			r.stats.Arrivals++
		}
		if !open || j.spawn || m.Speed <= 0 || m.HP < 75 && m.Equipment.Cap == 0 && j.mode != "heal" {
			a.stop(w.TurnNo)
			continue
		}
		if a.sprint {
			if r.field.steps(n.index(m.Position)) >= 0 {
				*a = relayRun{active: true, anchor: m.Position, best: m.Position, turn: w.TurnNo}
				r.stats.Transfers++
			} else if n.ringArc(m.Position, r.entry) <= m.Speed || relayObstacle(w, m.Position) {
				a.stop(w.TurnNo)
				continue
			}
		}
		steps := r.distance(n, m.Position, a.sprint)
		if !relayTime(steps, m.Speed, w.TurnsRemaining()) || !a.progress(d, j, r) {
			a.stop(w.TurnNo)
			continue
		}
		if j.mode != "" {
			continue
		}
		if m.Position == r.goal {
			if !d.targets[probe] && !w.BallDangerSoft[probe] && d.free(m, probe) && d.safePath(j, []game.Point{probe}) && d.unthreatenedLanding(m, []game.Point{probe}) && !d.trappedByNextSweep(m, probe, false) {
				j.relay = true
				d.claimProbe(j, probe)
				if j.mode == "probe frontier" {
					r.stats.Probes++
				}
			}
			a.stop(w.TurnNo)
			continue
		}
		s := j.search
		s.strictRelay = true
		s.build(n, m, localRadius, a.sprint, m.VulnerableToBall(), max(1, d.trailPenalty(m)))
		s.strictRelay = false
		j.relay = true
		if a.sprint {
			if q, ok := d.ringWaypoint(j, r.entry); ok {
				d.claim(j, "ring sprint", q)
			} else {
				j.mode, j.target = "wait", m.Position
			}
		} else {
			q, ok := d.relayWaypoint(j, &r.field, steps)
			if ok {
				a.attempt = steps-r.field.steps(n.index(q)) >= min(4, steps, m.Speed) || !d.relayBallNear(m)
				d.claim(j, "relay", q)
			} else {
				j.mode, j.target = "wait", m.Position
			}
		}
	}
}

func (d *dispatch) relayBallNear(m game.Mouse) bool {
	for q := range d.w.BallDangerHard {
		if q.Dist(m.Position) <= m.Speed {
			return true
		}
	}
	for q := range d.w.BallDangerSoft {
		if q.Dist(m.Position) <= m.Speed {
			return true
		}
	}
	return false
}

// Use a reachable local landing, never a distant Manhattan gradient. On
// equally advancing paths prefer known safe trail and protective supplies.
func (d *dispatch) relayWaypoint(j *job, f *relayField, start int) (game.Point, bool) {
	m, s := j.mouse, j.search
	best, trail, gear := start, math.Inf(1), -1
	var target game.Point
	for _, slot := range s.order[1:s.count] {
		if int(s.localDist[slot]) > m.Speed {
			break
		}
		q := s.point(int(slot))
		left := f.steps(d.nav.index(q))
		if left < 0 || left >= start || left > best || d.targets[q] || !d.free(m, q) {
			continue
		}
		cost := s.trailCost[slot]
		pickup := combatLoot(m, d.w.Loot[q])
		if left < best || cost < trail || cost == trail && (pickup > gear || pickup == gear && q.Less(target)) {
			best, trail, gear, target = left, cost, pickup, q
		}
	}
	return target, best < start
}

// A 25-step search may go to either side of a wall. Only its first
// speed-sized prefix is reserved. The preferred band is a cost, not a wall.
func (d *dispatch) ringWaypoint(j *job, entry game.Point) (game.Point, bool) {
	m, s, n := j.mouse, j.search, d.nav
	ring := n.pinchRadius - 18
	best := math.Inf(-1)
	var target game.Point
	var first [localSize]int32
	arc := n.ringArc(m.Position, entry)
	for _, slot := range s.order[1:s.count] {
		first[slot] = slot
		if int(s.localDist[slot]) > m.Speed {
			first[slot] = first[s.localParent[slot]]
		}
		end := s.point(int(first[slot]))
		if d.targets[end] || !d.free(m, end) {
			continue
		}
		q := s.point(int(slot))
		gain := arc - n.ringArc(q, entry)
		score := float64(gain) - 1.25*math.Abs(radial(q, n.center)-ring) - .4*math.Abs(radial(end, n.center)-ring)
		score -= .02*s.trailCost[first[slot]] + float64(s.softSteps[first[slot]])
		if score > best || score == best && end.Less(target) {
			best, target = score, end
		}
	}
	return target, !math.IsInf(best, -1)
}
