package strategy

import (
	"context"
	"math"
	"time"

	"datsescape/internal/game"
)

const (
	macroHorizon              = 160
	macroWindow               = 2*macroHorizon + 3
	macroMaxExpansionsPerTurn = game.MaxMacroExpansionsPerTurn
	macroPlanDeadline         = 1500 * time.Microsecond
	macroMinSlice             = 750 * time.Microsecond
	macroFirstBatch           = 320
	macroSoloCourierBatch     = 2048
)

type macroNode struct {
	cell, parent int32
	depth        uint8
	first        int8
}

// The tree belongs to its original start until exhausted. A moving mouse
// rejoins the resulting route using its current local search.
type macroSearch struct {
	radialWeight, frontierWeight float64
	owner                        *routeState
	lastLeader                   game.Point
	lastRound                    string
	lastTrip, lastTurn           int
	lastID                       string
	origin, center, navOrigin    game.Point
	stride                       int
	queue                        []macroNode
	seen                         []uint32
	gen                          uint32
	head, best, band             int
	shortReach                   int
	score, radius                float64
	separated                    bool
	otherGoal                    game.Point
	otherPath                    []game.Point
	otherFirst                   game.Dir
}

func radial(p, c game.Point) float64 {
	dx, dy := float64(p[0]-c[0]), float64(p[1]-c[1])
	return math.Sqrt(dx*dx + dy*dy)
}

func (s *macroSearch) start(n *FlatNav, j *job, other *job) {
	if s.seen == nil {
		s.seen = make([]uint32, macroWindow*macroWindow)
		s.queue = make([]macroNode, 0, min(len(n.cost), 1+2*macroHorizon*(macroHorizon+1)))
	}
	s.gen++
	if s.gen == 0 {
		clear(s.seen)
		s.gen = 1
	}
	s.owner, s.origin, s.center, s.navOrigin, s.stride = j.route, j.mouse.Position, n.center, n.origin, n.stride
	s.radius = radial(s.origin, s.center)
	s.shortReach = 0
	if scout(j.mouse) {
		s.shortReach = 2 * j.mouse.Speed
	}
	s.head, s.best, s.band, s.score = 0, -1, -1, math.Inf(-1)
	s.separated = other != nil
	s.otherFirst = ""
	s.otherPath = nil
	if other != nil {
		s.otherGoal = other.route.macroGoal
		s.otherPath = other.route.macroPath
		if other.mouse.Position.Dist(s.origin) <= 2 {
			s.otherFirst = other.route.macroFirst
		}
	}
	i := n.index(s.origin)
	s.queue = append(s.queue[:0], macroNode{cell: int32(i), parent: -1, first: -1})
	s.seen[(macroWindow/2)*macroWindow+macroWindow/2] = s.gen
}

func (n *FlatNav) strictFrontier(id int) bool {
	if !n.passable(id) || n.cellKind[id] == game.Unknown || n.cellKind[id] == game.Spawn {
		return false
	}
	for _, delta := range [...]int{-n.stride, 1, n.stride, -1} {
		j := id + delta
		if n.cellKind[j] == game.Unknown && n.cost[j] != 0 && !n.isPinch(j) {
			return true
		}
	}
	return false
}

func (s *macroSearch) candidate(n *FlatNav, idx int, q game.Point) {
	node := s.queue[idx]
	if s.owner.ignoredFrontier(q, n.world.TurnNo) || s.separated && s.otherGoal.Dist(q) < 25 {
		return
	}
	gain := s.radius - radial(q, s.center)
	if s.separated {
		if gain < 10 {
			return
		}
		// The first scout will already inspect this corridor on its way.
		for _, p := range s.otherPath {
			if p.Dist(q) <= 5 {
				return
			}
		}
	}
	band := 0
	switch {
	case gain >= 20:
		band = 3
	case gain >= 10:
		band = 2
	case gain >= 0:
		band = 1
	}
	// The degree of the opening distinguishes fresh corridors from the
	// last unseen cell behind a corner. Count only strict, passable fog.
	opening := 0
	for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
		near := int(node.cell) + off
		if n.cellKind[near] != game.Unknown || !n.passable(near) || n.isPinch(near) {
			continue
		}
		opening++
		far := near + off
		if n.passable(far) && n.cellKind[far] == game.Unknown && !n.isPinch(far) {
			opening++
		}
	}
	// Score the unknown side of the boundary, not just its last known
	// tile. An opening into the downhill corridor can advance the survey;
	// a rear-facing shadow along that same corridor usually cannot.
	id := int(node.cell)
	left := int32(unreachable)
	for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
		near := id + off
		if n.cellKind[near] == game.Unknown && n.passable(near) && !n.isPinch(near) {
			left = min(left, n.distance(near))
		}
	}
	score := s.radialWeight*gain - 0.22*float64(node.depth) + s.frontierWeight*float64(opening)
	if potential, origin := n.distance(id), n.distance(n.index(s.origin)); potential != unreachable && origin != unreachable && left != unreachable {
		// A known detour has an actual walking cost. The remainder of the
		// reverse field charges extra for travel through unobserved cells.
		score += 0.05 * float64(origin-left-int32(node.depth)*floorCost)
		if left < potential {
			score += 8 * s.frontierWeight
			// Let a fresh opening within two moves compete with a distant
			// radial target if its walking cost is paid back by the field.
			// A courier committed to a known detour retains the radial bands.
			if _, visited := n.world.Visits[q]; !visited && int(node.depth) <= s.shortReach &&
				gain >= float64(s.shortReach)/2 && origin-left >= int32(node.depth)*floorCost {
				band = 3
			}
		}
	}
	// A frontier repeatedly inspected from this pocket is a poor place
	// to seek new information. Use the branch's actual survey history.
	if seen := s.owner.sectorVisits[sector(q)]; seen > 0 {
		score -= float64(min(seen, 12)) * 1.8
	}
	if _, seen := n.world.Visits[q]; seen {
		score -= 4
	}
	if s.otherFirst != "" && node.first >= 0 && game.Directions[node.first] == s.otherFirst {
		score -= 6
	}
	if band > s.band || band == s.band && score > s.score {
		s.best, s.band, s.score = idx, band, score
	}
}

// Expansion count is shared between both scouts, including resumed trees.
// Check the wall clock in batches so it stays off the inner neighbour loop.
func (s *macroSearch) expand(ctx context.Context, n *FlatNav, m game.Mouse, budget *int, deadline time.Time) bool {
	steps := n.world.StepsFor(m)
	offsets := [4]int{-n.stride, 1, n.stride, -1}
	localOffsets := [4]int{-macroWindow, 1, macroWindow, -1}
	// A lone loaded courier has no other scout to finish a detour. Give it
	// one larger, bounded batch before yielding to the soft clock. The
	// caller's node budget and context cancellation still apply throughout.
	firstBatch := macroFirstBatch
	if len(n.world.Mice) == 1 && m.Pocket.Coins >= 3 {
		firstBatch = macroSoloCourierBatch
	}
	first := s.head
	for s.head < len(s.queue) && *budget > 0 {
		if (s.head-first)%64 == 0 && (ctx.Err() != nil || s.head-first >= firstBatch && time.Now().After(deadline)) {
			return false
		}
		idx := s.head
		node := s.queue[idx]
		s.head++
		*budget--
		i := int(node.cell)
		p := n.point(i)
		if n.strictFrontier(i) {
			s.candidate(n, idx, p)
		}
		if node.depth >= macroHorizon {
			continue
		}
		local := (p[1]-s.origin[1]+macroWindow/2)*macroWindow + p[0] - s.origin[0] + macroWindow/2
		for dir, delta := range offsets {
			id, slot := i+delta, local+localOffsets[dir]
			if s.seen[slot] == s.gen || n.cost[id] == 0 {
				continue
			}
			kind := n.cellKind[id]
			if kind != game.Floor && kind != game.ExitCandidate && kind != game.ExitConfirmed {
				continue
			}
			q := p.Add(game.Directions[dir].Delta())
			if n.activeTraps[q] || n.world.CautionAt(q) || !steps.CanEnter(p, q, kind, false) {
				continue
			}
			first := node.first
			if first < 0 {
				first = int8(dir)
			}
			s.seen[slot] = s.gen
			s.queue = append(s.queue, macroNode{int32(id), int32(idx), node.depth + 1, first})
		}
	}
	return s.head == len(s.queue)
}

func (s *macroSearch) save(n *FlatNav, r *routeState) {
	r.macroPath = r.macroPath[:0]
	if s.best <= 0 {
		return
	}
	node := s.queue[s.best]
	r.macroGoal = n.point(int(node.cell))
	r.macroFirst = game.Directions[node.first]
	r.macroPath = s.copyPath(n, r.macroPath)
	r.macroRem, r.macroNoProgress, r.macroTurn = math.MaxInt, 0, -1
}

func (s *macroSearch) copyPath(n *FlatNav, dst []game.Point) []game.Point {
	dst = dst[:0]
	var reverse [macroHorizon + 1]game.Point
	count := 0
	for i := int32(s.best); i >= 0; i = s.queue[i].parent {
		reverse[count] = n.point(int(s.queue[i].cell))
		count++
	}
	for i := count - 1; i >= 0; i-- {
		dst = append(dst, reverse[i])
	}
	return dst
}

// Measure remaining walking steps, including a safe rejoin if a defence
// forced the mouse off-path. The absolute radius may temporarily increase.
func (d *dispatch) macroWaypoint(j *job) (game.Point, bool) {
	r, m := j.route, j.mouse
	path := r.macroPath
	if len(path) < 2 || !d.nav.strictFrontier(d.nav.index(r.macroGoal)) || m.Position == r.macroGoal {
		return game.Point{}, false
	}
	remaining := math.MaxInt
	at := -1
	var target game.Point
	found := false
	for i, q := range path {
		steps := j.search.steps(q)
		if steps < 0 {
			continue
		}
		rem := len(path) - 1 - i + steps
		if rem <= remaining {
			remaining = rem
			at = i
		}
		if steps > 0 && steps <= m.Speed && d.free(m, q) {
			target, found = q, true
		}
	}
	if !found || at < 0 {
		return game.Point{}, false
	}
	for _, q := range path[max(0, len(path)-1-remaining):] {
		id := d.nav.index(q)
		if !d.nav.passable(id) || d.nav.cellKind[id] == game.Unknown || d.nav.cellKind[id] == game.Spawn || d.nav.activeTraps[q] || d.w.CautionAt(q) {
			return game.Point{}, false
		}
	}
	if r.macroTurn != d.w.TurnNo {
		if remaining >= r.macroRem {
			r.macroNoProgress++
		} else {
			r.macroNoProgress = 0
		}
		r.macroRem, r.macroTurn = remaining, d.w.TurnNo
	}
	if r.macroNoProgress >= 3 {
		return game.Point{}, false
	}
	return target, true
}

func (d *dispatch) macroRole(j *job, search *macroSearch, other *job, budget *int, deadline time.Time, ctx context.Context) bool {
	r := j.route
	if d.w.TurnNo < r.flatUntil {
		search.owner = nil
		return false
	}
	if len(d.jobs) == 1 && scout(j.mouse) && d.directCenterLane(j.mouse.Position) {
		// The center field and the only forward passage agree. Its regular
		// prefix also takes the first safe fog step when speed is left.
		r.macroPath = r.macroPath[:0]
		search.owner = nil
		d.claim(j, "search center", d.nav.center)
		return true
	}
	if len(r.macroPath) > 0 && other != nil && r.macroGoal.Dist(other.route.macroGoal) < 25 {
		r.macroPath = r.macroPath[:0]
	}
	if len(r.macroPath) > 0 {
		goalRadius := radial(r.macroGoal, d.nav.center)
		for _, q := range d.w.Cells {
			if j.search.steps(q) > 0 && radial(q, d.nav.center)+20 < goalRadius && d.nav.strictFrontier(d.nav.index(q)) {
				r.macroPath = r.macroPath[:0]
				break
			}
		}
	}
	// On arrival inspect the adjacent unseen tile before starting another tree.
	if len(r.macroPath) > 0 && j.mouse.Position == r.macroGoal {
		if q, ok := d.probeAt(j); ok {
			r.avoidFrontier(r.macroGoal, d.w.TurnNo)
			r.macroPath = r.macroPath[:0]
			r.endEscape()
			d.claimProbe(j, q)
			return true
		}
	}
	prevRem := r.macroRem
	wp, ok := d.macroWaypoint(j)
	if r.macroNoProgress >= 3 && len(r.macroPath) > 0 {
		r.yieldMacro(d.w.TurnNo)
		search.owner = nil
		return false
	}
	// Radial stalls are expected on a detour. A detected closed circuit
	// overrides it only if the mouse failed to follow the commanded prefix
	// or actually stopped getting closer along that route.
	followed := d.w.LastAccepted.RoundID == d.w.RoundID && d.w.LastAccepted.TurnNo == d.w.TurnNo-1 &&
		r.macroIssued == d.w.TurnNo-1 && r.macroExpected == j.mouse.Position
	if r.escapeUntil > d.w.TurnNo && len(r.loopSectors) > 0 && (!followed || !ok || r.macroRem >= prevRem) {
		return false
	}
	if !ok {
		if r.escapeUntil > d.w.TurnNo && (r.hasEscapeGoal || len(r.loopSectors) > 0) && len(r.macroPath) == 0 {
			return false
		}
		r.macroPath = r.macroPath[:0]
		if d.nav.index(j.mouse.Position) < 0 {
			return false
		}
		if search.owner != r || search.center != d.nav.center || search.navOrigin != d.nav.origin || search.stride != d.nav.stride ||
			search.separated != (other != nil) || other != nil && search.otherGoal != other.route.macroGoal {
			search.start(d.nav, j, other)
			search.radialWeight = 3 * d.cfg.Weights.CenterProgress
			search.frontierWeight = d.cfg.Weights.Frontier / 5
		}
		if !search.expand(ctx, d.nav, j.mouse, budget, deadline) {
			return false
		}
		if search.best == 0 && d.free(j.mouse, j.mouse.Position) {
			if q, ok := d.probeAt(j); ok {
				search.owner = nil
				r.avoidFrontier(j.mouse.Position, d.w.TurnNo)
				d.claimProbe(j, q)
				return true
			}
		}
		search.save(d.nav, r)
		search.owner = nil
		wp, ok = d.macroWaypoint(j)
		if !ok {
			r.macroPath = r.macroPath[:0]
			return false
		}
	}
	// A newly selected or missed minor frontier can point back into the
	// hazard which just forced a detour. Prefer a reachable way around it
	// when the local field also says the proposed landing loses ground.
	m, n := j.mouse, d.nav
	if (!followed || r.macroRem >= prevRem) && d.shorterOpening(j, wp) {
		r.yieldMacro(d.w.TurnNo)
		return false
	}
	if (!followed || r.macroPath[0] == m.Position) && d.w.TurnNo-r.progressTurn >= 10 &&
		radial(m.Position, n.center)-radial(r.macroGoal, n.center) < 20 &&
		n.distance(n.index(wp)) >= n.distance(n.index(m.Position)) && d.barrierAhead(m) {
		if q, ok := d.bypassWaypoint(m); ok && d.free(m, q) && n.distance(n.index(q)) < n.distance(n.index(m.Position)) {
			d.claim(j, "bypass hazard", q)
			return true
		}
	}
	r.endEscape()
	mode := "macro scout"
	if !macroScoutEligible(j.mouse) {
		mode = "macro courier"
	}
	d.claim(j, mode, wp)
	return true
}

// Compare walking costs from the current position. Let the local field take
// a different, unexplored opening when it saves at least two turns and the
// opening itself is within two moves. A known detour out of a cul-de-sac
// remains committed if there is no downhill passage on another branch.
func (d *dispatch) shorterOpening(j *job, waypoint game.Point) bool {
	r, s, n := j.route, j.search, d.nav
	if r.macroRem <= localRadius {
		return false
	}
	start, goal := n.distance(n.index(j.mouse.Position)), n.distance(n.index(r.macroGoal))
	if start == unreachable || goal == unreachable {
		return false
	}
	speed := max(1, j.mouse.Speed)
	cutoff := goal + int32((r.macroRem-2*speed)*floorCost)
	first := s.firstDir[s.slot(waypoint)]
	for _, slot := range s.order[1:s.count] {
		steps := s.localDist[slot]
		if steps > int32(2*speed) {
			break
		}
		if s.firstDir[slot] == first {
			continue
		}
		q := s.point(int(slot))
		id := n.index(q)
		left := n.distance(id)
		if left >= start || left+steps*floorCost >= cutoff || !d.freshOpening(q, id) || r.ignoredFrontier(q, d.w.TurnNo) {
			continue
		}
		if d.free(j.mouse, q) {
			return true
		}
	}
	return false
}

// An unvisited edge of known floor opens a shortcut only if the next
// unknown step itself goes downhill. A side wall in fog is not evidence.
func (d *dispatch) freshOpening(q game.Point, id int) bool {
	n := d.nav
	if _, tried := d.w.Visits[q]; tried || !n.passable(id) || n.cellKind[id] != game.Floor {
		return false
	}
	left := n.distance(id)
	for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
		i := id + off
		if n.cellKind[i] == game.Unknown && n.passable(i) && !n.isPinch(i) && n.distance(i) < left {
			return true
		}
	}
	return false
}

func (r *routeState) yieldMacro(turn int) {
	r.avoidFrontier(r.macroGoal, turn)
	r.macroPath = r.macroPath[:0]
	r.flatUntil, r.flatFallbacks = turn+6, r.flatFallbacks+1
}

func (d *dispatch) directCenterLane(pos game.Point) bool {
	delta := d.nav.center.Sub(pos)
	if delta == (game.Point{}) || delta[0] != 0 && delta[1] != 0 {
		return false
	}
	step := game.Point{max(-1, min(1, delta[0])), max(-1, min(1, delta[1]))}
	if !d.nav.passable(d.nav.index(pos.Add(step))) {
		return false
	}
	side := game.Point{-step[1], step[0]}
	walls := 0
	for _, p := range [...]game.Point{pos, pos.Sub(step)} {
		for _, q := range [...]game.Point{p.Add(side), p.Sub(side)} {
			if d.w.Grid[q].Kind == game.Wall {
				walls++
			}
		}
	}
	return walls >= 3
}

// A single-width mouth near the rim is an observable straight corridor.
// Keep the local scout's final fog probe and the courier's safer first look.
func (d *dispatch) narrowMouth(p, step game.Point) bool {
	side := game.Point{-step[1], step[0]}
	for _, q := range [...]game.Point{p, p.Add(step)} {
		if d.w.Grid[q.Add(side)].Kind != game.Wall || d.w.Grid[q.Sub(side)].Kind != game.Wall {
			return false
		}
	}
	return true
}

func (d *dispatch) claimProbe(j *job, q game.Point) {
	m := j.mouse
	delta := q.Sub(m.Position)
	if m.Equipment.Cap == 0 && (m.Pocket.Coins >= 2 || m.HP <= 75) && m.Facing.Delta() != delta && d.narrowMouth(m.Position, delta) && d.free(m, m.Position) {
		for _, dir := range game.Directions {
			if dir.Delta() == delta {
				j.action.Facing = dir
				break
			}
		}
		d.claim(j, "look at frontier", m.Position)
		return
	}
	d.claim(j, "probe frontier", q)
}

func (d *dispatch) finishNarrowFrontier(j *job, path []game.Point) []game.Point {
	m := j.mouse
	end := path[len(path)-1]
	if end != j.route.macroGoal || len(path) >= m.Speed || m.Pocket.Coins >= 2 || m.HP <= 75 && m.Equipment.Cap == 0 {
		return path
	}
	from := m.Position
	if len(path) > 1 {
		from = path[len(path)-2]
	}
	step := end.Sub(from)
	q := end.Add(step)
	if m.Facing.Delta() != step || d.w.Grid[q].Kind != game.Unknown || !d.narrowMouth(end, step) || d.targets[q] || !d.free(m, q) || d.blockedFog(q) || d.w.CautionAt(q) || d.w.BallDangerSoft[q] {
		return path
	}
	probe := append(path, q)
	if !d.safePath(j, probe) || !d.unthreatenedLanding(m, probe) {
		return path
	}
	return probe
}

func (d *dispatch) probeAt(j *job) (game.Point, bool) {
	n, m := d.nav, j.mouse
	best := int64(math.MaxInt64)
	var target game.Point
	for _, dir := range game.Directions {
		q := m.Position.Add(dir.Delta())
		i := n.index(q)
		if !n.passable(i) || n.cellKind[i] != game.Unknown || n.isPinch(i) || !d.free(m, q) || d.w.CautionAt(q) {
			continue
		}
		cost := int64(n.distance(i)) + int64(q.Dist(n.center))
		if d.w.BallDangerSoft[q] {
			cost += 300
		}
		if cost < best {
			best, target = cost, q
		}
	}
	return target, best != math.MaxInt64
}

func (r *routeState) avoidFrontier(p game.Point, turn int) {
	r.macroAvoid[r.nextAvoid] = stalePocket{p, turn + 30}
	r.nextAvoid = (r.nextAvoid + 1) % len(r.macroAvoid)
}
func (r *routeState) ignoredFrontier(p game.Point, turn int) bool {
	for _, v := range r.macroAvoid {
		if v.until > turn && v.p.Dist(p) <= 2 {
			return true
		}
	}
	return false
}

func macroScoutEligible(m game.Mouse) bool {
	return m.Pocket.Coins < 3 && (m.HP > 50 || m.Equipment.Cap > 0)
}

func (d *dispatch) localExitRoute(j *job) bool {
	if j.mouse.Position.Dist(d.nav.center) > localRadius {
		return false
	}
	for _, q := range d.nav.goals {
		if j.search.steps(q) >= 0 {
			return true
		}
	}
	return false
}

func (d *dispatch) assignMacro(searches *[2]macroSearch, started time.Time, ctx context.Context) {
	budget := macroMaxExpansionsPerTurn
	if len(d.jobs) > 1 && d.cfg.MacroSquadBudget > 0 {
		budget = min(budget, d.cfg.MacroSquadBudget)
	}
	now := time.Now()
	// A cold global wave can consume the usual reserve. Keep a short
	// slice for progress while still capping the time spent on the BFS.
	deadline := started.Add(12 * time.Millisecond)
	if earliest := now.Add(macroMinSlice); deadline.Before(earliest) {
		deadline = earliest
	}
	if latest := now.Add(macroPlanDeadline); deadline.After(latest) {
		deadline = latest
	}
	limit := 1
	if d.cfg.EnableDualScout {
		limit = 2
	}
	var leader *job
	var selected [2]*job
	for slot := 0; slot < limit; slot++ {
		prev := &searches[slot]
		transfer := prev.lastRound == d.w.RoundID && prev.lastTrip == d.w.Expedition.Number && prev.lastTurn+1 == d.w.TurnNo
		var best *job
		bestScore := math.Inf(1)
		for i := range d.jobs {
			j := &d.jobs[i]
			if j.mode != "" || j.spawn || j.mouse.Speed <= 0 || leader == j || d.localExitRoute(j) ||
				len(d.jobs) > 1 && (!macroScoutEligible(j.mouse) || d.cfg.EnablePelotonFix && !scout(j.mouse)) {
				continue
			}
			score := radial(j.mouse.Position, d.nav.center) + float64(8*j.mouse.Pocket.Coins-
				12*min(1, j.mouse.Equipment.Cap)-8*min(1, j.mouse.Equipment.Boots)-3*min(2, j.mouse.Pocket.Cheese))
			if transfer && j.mouse.ID != prev.lastID {
				score = float64(j.mouse.Position.Dist(prev.lastLeader))
				if j.mouse.Pocket.Coins != 0 {
					score += float64(d.nav.width + d.nav.height + j.mouse.Pocket.Coins)
				}
			}
			if j.route.wasScout && j.route.scoutSlot == slot {
				score -= 1000
			}
			if len(j.route.macroPath) > 0 {
				score -= 10
			}
			if score < bestScore || score == bestScore && best != nil && j.mouse.ID < best.mouse.ID {
				best, bestScore = j, score
			}
		}
		if best == nil && leader == nil {
			// When the healthy scouts have fallen, independently operating
			// couriers still need a known-floor route out of their pocket.
			for i := range d.jobs {
				j := &d.jobs[i]
				if j.mode != "" || j.spawn || j.mouse.Speed <= 0 || d.localExitRoute(j) {
					continue
				}
				score := radial(j.mouse.Position, d.nav.center)
				if d.cfg.EnablePelotonFix {
					score += float64(j.mouse.Pocket.Coins * (d.nav.width + d.nav.height))
				}
				if best == nil || score < bestScore {
					best, bestScore = j, score
				}
			}
		}
		if best == nil {
			break
		}
		selected[slot] = best
		available := budget
		if len(d.jobs) >= 7 && limit == 2 && slot == 0 {
			available = (budget + 1) / 2
		}
		left := available
		assigned := d.macroRole(best, &searches[slot], leader, &left, deadline, ctx)
		budget -= available - left
		if !assigned && slot > 0 {
			selected[slot] = nil
			break
		}
		prev.lastRound, prev.lastTrip, prev.lastTurn = d.w.RoundID, d.w.Expedition.Number, d.w.TurnNo
		prev.lastLeader, prev.lastID = best.mouse.Position, best.mouse.ID
		best.route.scoutSlot = slot
		best.macroScout = assigned
		if leader == nil {
			if !assigned {
				break // There is no independent second branch until the first one is known.
			}
			leader = best
		}
	}
	for i := range d.jobs {
		j := &d.jobs[i]
		j.route.wasScout = selected[0] == j || selected[1] == j
		if !j.route.wasScout {
			j.route.macroPath = j.route.macroPath[:0]
		}
	}
}
