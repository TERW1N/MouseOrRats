package strategy

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

// Keep a complete independent command before doing any work proportional to
// map size. Returning the whole fallback also preserves its endpoint reservations.
func (d *dispatch) fallback() game.TickDecision {
	w := d.w
	result := game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo}, Goals: make(map[string]game.Goal)}
	claimed := make(map[game.Point]bool)
	center := w.Estimate.Center
	if !w.Estimate.Valid {
		if size := w.MapSize(); size != [2]int{} {
			center = game.Point{size[0] / 2, size[1] / 2}
		} else if d.cfg.PriorCenter != nil {
			center = *d.cfg.PriorCenter
		}
	}
	for _, m := range w.Mice {
		if m.HP <= 0 {
			continue
		}
		best, bestRadial := math.MaxInt, math.MaxInt
		bestRank := 2
		movement := w.StepsFor(m)
		inside := w.MouseSpawn[m.ID] == game.SpawnInside && m.ImmunityTurns == 0
		var step game.Point
		if m.Speed > 0 {
			for _, dir := range game.Directions {
				q := m.Position.Add(dir.Delta())
				if !w.CanMouseStep(m, m.Position, q) || claimed[q] || !d.free(m, q) || w.StepHazard(q, m.Equipment.Cap) {
					continue
				}
				score := 4 * q.Dist(center)
				radial := 0
				if inside {
					// Resolve a Manhattan tie in favor of the inward axis of the rim.
					delta := q.Sub(center)
					radial = delta[0]*delta[0] + delta[1]*delta[1]
				}
				if w.Grid[q].Kind == game.Unknown {
					score += 2
				}
				if w.BallDangerSoft[q] && m.Equipment.Cap == 0 {
					score += 100
				}
				rank := 1
				if inside && w.Grid[q].Kind != game.Spawn && !movement.RoomGap(q) &&
					(movement.OutsideAt(q) || d.nav != nil && d.nav.world == w && d.nav.round == w.RoundID &&
						d.nav.version == w.GridVersion && d.nav.distance(d.nav.index(q)) < unreachable) {
					rank = 0
				}
				if rank < bestRank || rank == bestRank && (score < best || score == best && radial < bestRadial) {
					bestRank, best, bestRadial, step = rank, score, radial, q
				}
			}
		}
		var path []game.Point
		if best != math.MaxInt {
			path = []game.Point{step}
		} else if m.Speed > 0 && !d.free(m, m.Position) {
			// Every safe neighbour may be a reserved endpoint. Cross an ally on
			// known floor to reach the first free landing beyond it.
			path = d.escapePath(m, claimed)
		}
		a, mode := defend(m, w.DashHits[m.Position], w.BallDangerHard[m.Position], len(path) > 0)
		if w.UnsafeStop(m.Position) || w.BallParking[m.Position] > 0 && m.Equipment.Cap == 0 && len(path) > 0 {
			a, mode = game.MouseAction{}, ""
		}
		target := m.Position
		if mode == "" {
			if len(path) > 0 {
				target = path[len(path)-1]
				a.Path, mode = path, "fallback step"
				claimed[target] = true
			} else {
				a.Facing, mode = m.Facing, "hold"
				if a.Facing.Delta() == (game.Point{}) {
					a.Facing = game.Up
				}
			}
		}
		a.ID = m.ID
		result.Mice = append(result.Mice, a)
		result.Goals[m.ID] = game.Goal{Mode: mode, Target: target}
	}
	return result
}

func (d *dispatch) escapePath(m game.Mouse, claimed map[game.Point]bool) []game.Point {
	type node struct {
		p             game.Point
		parent, steps int
		crossed       bool
	}
	movement := d.w.StepsFor(m)
	nodes := []node{{p: m.Position, parent: -1}}
	seen := map[game.Point]bool{m.Position: true}
	bestDmg, bestParent := m.HP, -1
	var bestEnd game.Point
	forcedParent := -1
	var forcedEnd game.Point
	unsafeHere := d.w.UnsafeStop(m.Position) || game.BallDamage(d.w.BallDangerHard[m.Position], m.Equipment.Cap) > 0
	for i := 0; i < len(nodes); i++ {
		from := nodes[i]
		if from.steps >= min(localRadius, m.Speed) {
			continue
		}
		for _, dir := range game.Directions {
			p := from.p.Add(dir.Delta())
			if p == m.Position || !movement.CanStep(from.p, p, from.crossed) || d.w.StepHazard(p, m.Equipment.Cap) {
				continue
			}
			// The fallback tree can cross two different ball legs with a cap.
			// Reject that branch before accepting a superficially safe landing.
			hits := d.w.BallDangerHard[p]
			if m.Equipment.Cap > 0 && len(d.w.BallDangerHard) > 0 {
				var path [localRadius]game.Point
				path[from.steps] = p
				for k := i; nodes[k].steps > 0; k = nodes[k].parent {
					path[nodes[k].steps-1] = nodes[k].p
				}
				hits = d.w.BallContacts(m.Position, path[:from.steps+1])
				if hits-d.w.BallParking[p] > 1 {
					continue
				}
			}
			id := d.ends[p]
			if game.BallDamage(hits, m.Equipment.Cap) <= 0 && !claimed[p] && (id == "" || id == m.ID) {
				damage := incoming(d.w.DashHits[p], dir, m.Equipment.Armor > 0)
				if m.ImmunityTurns > 0 {
					damage = 0
				}
				if unsafeHere && forcedParent < 0 && damage < m.HP && d.w.SurvivesRearmingHatch(m, p, hits) {
					forcedParent, forcedEnd = i, p
				}
				if !d.w.UnsafeStop(p) && damage < bestDmg {
					bestDmg, bestParent, bestEnd = damage, i, p
					if damage == 0 {
						break
					}
				}
			}
			if !seen[p] && d.w.Grid[p].Kind != game.Unknown {
				nodes = append(nodes, node{p, i, from.steps + 1, from.crossed || movement.OutsideAt(p)})
			}
			seen[p] = true
		}
		if bestDmg == 0 {
			break
		}
	}
	if bestParent < 0 {
		bestParent, bestEnd = forcedParent, forcedEnd
	}
	if bestParent < 0 {
		return nil
	}
	path := make([]game.Point, nodes[bestParent].steps+1)
	path[len(path)-1] = bestEnd
	for k := bestParent; nodes[k].steps > 0; k = nodes[k].parent {
		path[nodes[k].steps-1] = nodes[k].p
	}
	return path
}

type endpoint struct {
	tier                     int
	score                    int64
	proximity, steps, parent int
	end                      game.Point
	facing                   game.Dir // A turn on the current cell.
	valid                    bool
}

func (e endpoint) beats(b endpoint) bool {
	if !b.valid || e.tier != b.tier {
		return !b.valid || e.tier < b.tier
	}
	if e.score != b.score {
		return e.score < b.score
	}
	if e.proximity != b.proximity {
		return e.proximity < b.proximity
	}
	return e.steps < b.steps
}

// A clear ray and its two flanks approximate the forward field of view.
// The blocked halo stops the ray before any array access can leave the grid.
func (n *FlatNav) forwardView(end, delta, side int, downhill bool) (bonus int, opens bool) {
	if downhill {
		bonus = 3
	}
	i := end
	for range 10 {
		i += delta
		if n.cost[i] == 0 {
			break
		}
		if n.cellKind[i] == game.Unknown ||
			n.cost[i+side] != 0 && n.cellKind[i+side] == game.Unknown ||
			n.cost[i-side] != 0 && n.cellKind[i-side] == game.Unknown {
			return bonus + 2, downhill
		}
	}
	return bonus, false
}

// Exact nearby assignments use the known route to their particular landing.
// Distant approaches share the Dial potential, including directed spawn doors.
func (d *dispatch) waypoint(j *job) (game.Point, bool) {
	m := j.mouse
	steps := j.search.steps(j.target)
	immediate := steps > 0 && steps <= m.Speed && (j.mode == "exit" || j.mode == "check candidate")
	if j.mode == "loot" && steps <= m.Speed {
		if steps > 0 && d.w.BallDangerHard[j.target] == 0 && !d.w.DashDanger[j.target] &&
			d.safePath(j, j.search.path(j.target, m.Speed)) {
			return j.target, true
		}
		d.release(j)
		d.destination(j)
	}
	if r := j.route; r != nil && r.escapeUntil > d.w.TurnNo && !j.spawn && !immediate {
		if p, ok := d.escapeWaypoint(j); ok {
			d.release(j)
			j.mode, j.target = "escape", r.escapeGoal
			return p, true
		}
	}
	steps = j.search.steps(j.target)
	precise := j.mode == "loot" || j.mode == "scout branch" || j.spawn || j.mode == "queue" ||
		steps >= 0 && steps <= m.Speed ||
		(j.mode == "search center" || j.mode == "exit" || j.mode == "approach" || j.mode == "check candidate") && steps > 0
	if precise && j.search != nil {
		if path := j.search.path(j.target, m.Speed); len(path) > 0 {
			return path[len(path)-1], true
		}
	}
	if !precise && !scout(m) && len(d.w.OwnSafe) > 0 && (j.route == nil || d.w.TurnNo-j.route.progressTurn < 10) {
		if p, ok := d.trailWaypoint(j); ok {
			return p, true
		}
	}
	if !precise && d.barrierAhead(m) {
		if p, ok := d.bypassWaypoint(m); ok {
			return p, true
		}
	}
	return j.target, precise
}

// A moving ball does not modify the shared wave. When a sweep cuts across its
// descent, a speed-sized search alone can alternate between the two closest
// safe cells forever. Look for a way around it in the 25-step neighbourhood.
func (d *dispatch) barrierAhead(m game.Mouse) bool {
	w, n := d.w, d.nav
	start := n.distance(n.index(m.Position))
	ahead := func(p game.Point) bool {
		return m.Position.Dist(p) <= localRadius && n.distance(n.index(p)) < start
	}
	if m.Equipment.Cap == 0 {
		for p := range w.BallDangerHard {
			if ahead(p) {
				return true
			}
		}
		for p := range w.BallDangerSoft {
			if ahead(p) {
				return true
			}
		}
	}
	for p := range n.activeTraps {
		if ahead(p) {
			return true
		}
	}
	return false
}

func (d *dispatch) bypassWaypoint(m game.Mouse) (game.Point, bool) {
	s, n := d.bypass, d.nav
	s.build(n, m, localRadius, true, m.Equipment.Cap == 0)
	best, remaining := int64(math.MaxInt64), unreachable
	var goal game.Point
	for _, slot := range s.order[1:s.count] {
		q := s.point(int(slot))
		i := n.index(q)
		left, steps := n.distance(i), int(s.localDist[slot])
		// Rejoin the field outside the local search, reach a source, or
		// reveal a new frontier. An interior dead end certifies none of these.
		if left == unreachable || steps < localRadius && left != 0 && n.cellKind[i] != game.Unknown {
			continue
		}
		cost := int64(left) + int64(steps*floorCost)
		if n.cellKind[i] == game.Unknown {
			cost += int64(n.baseCost(i) - floorCost)
		}
		if cost < best || cost == best && left < remaining {
			best, remaining, goal = cost, left, q
		}
	}
	if best == math.MaxInt64 {
		return game.Point{}, false
	}
	path := s.path(goal, m.Speed)
	return path[len(path)-1], true
}

func (d *dispatch) gradient(j *job, index int) []game.Point {
	m, n, s := j.mouse, d.nav, d.bypass
	goal, precise := d.waypoint(j)
	immediateLoot := j.mode == "loot" && goal == j.target && j.search.steps(goal) > 0 && j.search.steps(goal) <= m.Speed
	soft := m.Equipment.Cap == 0 && len(d.w.BallDangerSoft) > 0
	choose := func(avoidSoft bool) endpoint {
		s.build(n, m, min(m.Speed, localRadius), false, avoidSoft, d.trailPenalty(m))
		return d.choosePrefix(j, index, goal, precise, avoidSoft)
	}
	best := choose(soft)
	if soft && (!best.valid || best.tier >= 2 && d.free(m, m.Position) && !d.w.BallDangerSoft[m.Position]) {
		// A ghost in the only forward corridor is a cost, never a permanent wall.
		other := choose(false)
		if other.valid && (!best.valid || other.tier < best.tier) {
			best = other
		} else {
			best = choose(true) // Restore the parents belonging to the safe route.
		}
	}
	if immediateLoot && (!best.valid || best.facing != "" || best.end != goal) {
		// Preserve the assignment even when every route to it crosses soft fog.
		return j.search.path(goal, m.Speed)
	}
	if !best.valid {
		return nil
	}
	if best.facing != "" {
		j.action.Facing = best.facing
		return nil
	}
	path := make([]game.Point, best.steps)
	path[best.steps-1] = best.end
	for k, i := best.steps-2, best.parent; k >= 0; k-- {
		path[k] = s.point(i)
		i = int(s.localParent[i])
	}
	return d.finishPrefix(j, path)
}

func (d *dispatch) finishPrefix(j *job, path []game.Point) []game.Point {
	m := j.mouse
	if last := len(path) - 1; last >= 1 && d.w.Grid[path[last]].Kind == game.Unknown {
		probe, corner, from := path[last], path[last-1], m.Position
		if last >= 2 {
			from = path[last-2]
		}
		movement := d.w.StepsFor(m)
		crossed := slices.ContainsFunc(path[:last], movement.OutsideAt)
		if probe.Sub(corner) != corner.Sub(from) && !d.w.BallDangerSoft[corner] && !d.trappedByNextSweep(m, corner, crossed) &&
			(m.ImmunityTurns > 0 || !d.w.DashDanger[corner]) {
			// Stop where lateral sight can resolve a blind bend. An observed
			// opening beyond it already supports taking the single fog step.
			opening := false
			crossed = crossed || movement.OutsideAt(probe)
			for _, dir := range game.Directions {
				p := probe.Add(dir.Delta())
				if p != corner && d.w.Grid[p].Kind != game.Unknown && movement.CanStep(probe, p, crossed) {
					opening = true
					break
				}
			}
			if !opening && d.safePath(j, path[:last]) {
				return path[:last]
			}
		}
	}
	if d.safePath(j, path) {
		return path
	}
	return nil
}

// Transit is safe this turn. Only the landing matters if the returning ball
// will cover it and every known first step out is swept, walled or trapped.
func (d *dispatch) trappedByNextSweep(m game.Mouse, p game.Point, crossed bool) bool {
	w := d.w
	if !w.NextBallSweep[p] || m.Equipment.Cap > 0 || w.Grid[p].Kind == game.ExitConfirmed {
		return false
	}
	movement := w.StepsFor(m)
	crossed = crossed || movement.OutsideAt(p)
	for _, dir := range game.Directions {
		q := p.Add(dir.Delta())
		if w.Grid[q].Kind == game.Unknown || !movement.CanStep(p, q, crossed) || w.NextBallSweep[q] {
			continue
		}
		if trap, known := w.TrapsKnown[q]; !known || trap.ActiveAgainTurn > w.TurnNo+1 {
			return false
		}
	}
	return true
}

func (d *dispatch) choosePrefix(j *job, index int, goal game.Point, precise, avoidSoft bool) endpoint {
	n, s, m := d.nav, d.bypass, j.mouse
	movement := d.w.StepsFor(m)
	start := n.index(m.Position)
	if start < 0 {
		return endpoint{}
	}
	distance := func(i int, p game.Point) int64 {
		if precise {
			return int64(p.Dist(goal)) * floorCost
		}
		if cost := n.distance(i); cost != unreachable {
			return int64(cost)
		}
		return int64(unreachable) + int64(p.Dist(goal))*floorCost
	}
	originCost := distance(start, m.Position)
	weighSoft := !avoidSoft && m.Equipment.Cap == 0 && len(d.w.BallDangerSoft) > 0
	cautious := !scout(m) || m.HP <= 75 && m.Equipment.Cap == 0
	escaping := j.route != nil && j.route.escapeUntil > d.w.TurnNo
	penalty := d.trailPenalty(m)
	offsets := [4]int{-n.stride, 1, n.stride, -1}
	localOffsets := [4]int{-localWidth, 1, localWidth, -1}
	var best endpoint
	for _, slot := range s.order[:s.count] {
		parent := int(slot)
		steps := int(s.localDist[parent]) + 1
		if steps > min(localRadius, m.Speed) {
			break
		}
		from := s.point(parent)
		fromID := n.index(from)
		for dir, delta := range offsets {
			id := fromID + delta
			q := from.Add(game.Directions[dir].Delta())
			if !n.mouseStep(movement, from, q, id, s.crossed[parent]) {
				continue
			}
			fog := n.cellKind[id] == game.Unknown
			if q == m.Position || !d.free(m, q) || avoidSoft && d.w.BallDangerSoft[q] {
				continue
			}
			endSlot := parent + localOffsets[dir]
			if s.stamp[endSlot] == s.localGen && int(s.localDist[endSlot]) < steps {
				// A different predecessor may give the same endpoint a better
				// facing. Reject it only when it actually revisits this path.
				cyclic := false
				for k := parent; k != localStart; k = int(s.localParent[k]) {
					if k == endSlot {
						cyclic = true
						break
					}
				}
				if cyclic {
					continue
				}
			}
			cost := distance(id, q)
			improves := cost < originCost
			if !escaping && cautious && fog && !improves && !d.w.Hazard(m.Position, m.Equipment.Cap) && !d.w.UnsafeStop(m.Position) {
				continue
			}
			tier := 0
			if !improves {
				tier = 2
			} else if cautious && fog {
				tier = 1
			}
			if escaping {
				tier = 0
			}
			score := cost*4 + int64(4*(s.trailCost[parent]+trailEntry(d.w, q, n.cellKind[id], penalty)))
			if j.route != nil && j.route.loopSectors[sector(q)] > d.w.TurnNo {
				score += 180
			}
			// Compare prefixes over the same movement horizon: deferring steps
			// is itself exposure when no cleared alternative exists.
			horizon := m.Speed
			if precise {
				horizon = min(horizon, m.Position.Dist(goal))
			}
			score += int64(2 * penalty * max(0, horizon-steps))
			if precise && q == goal && !(avoidSoft && d.w.BallDangerSoft[q]) {
				tier = -1
			}
			if escaping {
				if d.w.DashDanger[q] && m.ImmunityTurns == 0 {
					damage := incoming(d.w.DashHits[q], game.Directions[dir], m.Equipment.Armor > 0)
					if damage >= m.HP {
						continue
					}
					score += int64(damage)
				}
				score += j.route.escapeCost(q, dir, d.w)
			}
			if m.Equipment.Cap > 0 && len(d.w.BallDangerHard) > 0 {
				contacts := d.prefixContacts(m, s, parent, q)
				if contacts > 1 {
					continue
				}
				score += int64(contacts * 90)
			}
			if fog {
				if n.baseCost(id) == pinchUnknownCost {
					score += 4 * (pinchUnknownCost - fogCost)
				}
				score += 5 + 4*int64(penalty)
			}
			// A mouse with no reserve can take supplies along its assigned
			// route without a separate return trip to the same corridor.
			if m.Equipment.Cap == 0 && m.Pocket.Cheese == 0 && (!d.targets[q] || q == j.target) {
				if l, ok := d.w.Loot[q]; ok && l.LastSeenTurn == d.w.TurnNo {
					switch {
					case l.Cheese > 0 || l.Cap > 0:
						score -= 52
					case l.Bag && d.w.BagBlocked[m.ID][q] != m.InventorySig():
						score -= 28
					}
				}
			}
			// Differentiate equivalent routes of the rear scouts at forks.
			if len(d.w.Confirmed) == 0 && scout(m) && index >= 2 && len(d.leader) > 0 {
				firstDir := dir
				if parent != localStart {
					firstDir = int(s.firstDir[parent])
				}
				if m.Position.Add(game.Directions[firstDir].Delta()) == d.leader[0] {
					score += 25
				}
				if slices.Contains(d.leader, q) {
					score += 6
				}
			}
			if weighSoft {
				exposure := s.softSteps[parent]
				if d.w.BallDangerSoft[q] {
					exposure++
				}
				score += 100 * int64(exposure)
			}
			if best.valid && tier >= best.tier && score-5 > best.score && (improves || fog || cost > originCost) {
				continue
			}
			ahead := id + delta
			downhill := n.cost[ahead] != 0 && (n.distance(ahead) < n.distance(id) || distance(ahead, q.Add(game.Directions[dir].Delta())) < cost)
			bonus, opens := n.forwardView(id, delta, offsets[(dir+1)%4], downhill)
			_, visited := d.w.Visits[q]
			if cautious && !fog && !visited && opens && cost <= originCost {
				tier = 0
			}
			if d.trappedByNextSweep(m, q, s.crossed[parent]) {
				tier += 4
			}
			e := endpoint{tier: tier, score: score - int64(bonus), proximity: q.Dist(j.target), steps: steps, parent: parent, end: q, valid: true}
			if e.beats(best) {
				best = e
			}
		}
	}
	// One rotation can expose the next corridor without spending a blind step.
	// Once facing that way, the same rotation is ineligible on the next tick.
	if !escaping && cautious && (!best.valid || best.tier > 0) && d.free(m, m.Position) && !(avoidSoft && d.w.BallDangerSoft[m.Position]) {
		// If our present facing already opens a downhill frontier, use the probe.
		var turn game.Dir
		for dir, delta := range offsets {
			ahead := start + delta
			face := game.Directions[dir]
			if n.cost[ahead] == 0 {
				continue
			}
			if _, opens := n.forwardView(start, delta, offsets[(dir+1)%4], distance(ahead, m.Position.Add(face.Delta())) < originCost); opens {
				if face == m.Facing {
					return best
				}
				if turn == "" {
					turn = face
				}
			}
		}
		if turn != "" {
			return endpoint{tier: 0, facing: turn, valid: true}
		}
	}
	return best
}
