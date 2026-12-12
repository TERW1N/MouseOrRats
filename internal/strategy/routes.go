package strategy

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

func scout(m game.Mouse) bool {
	return m.Pocket.Coins < 2 && (m.HP > 50 || m.Equipment.Cap > 0)
}

func needsSupplies(m game.Mouse) bool {
	return m.HP <= 50 && m.Equipment.Cap == 0 && m.Pocket.Cheese == 0
}

func unknownBag(l game.Loot) bool {
	return l.HiddenBag || l.Bag && l.Pocket == (game.Pocket{}) && l.Equipment == (game.Equipment{})
}

func survivalLoot(l game.Loot, detour float64) bool {
	return l.Cheese > 0 && detour <= 16 || (l.Cap > 0 || unknownBag(l)) && detour <= 12
}

func (d *dispatch) trailPenalty(m game.Mouse) int {
	if scout(m) {
		return min(2, d.cfg.UnwalkedPenalty)
	}
	if d.cfg.EnablePelotonFix && len(d.w.Confirmed) == 0 {
		for _, peer := range d.w.Mice {
			if peer.HP > 0 && peer.ID != m.ID && scout(peer) && peer.Position.Dist(m.Position) <= localRadius {
				return max(18, d.cfg.UnwalkedPenalty)
			}
		}
	}
	return d.cfg.UnwalkedPenalty
}

func trailEntry(w *game.World, p game.Point, kind game.CellKind, penalty int) float64 {
	if penalty == 0 || kind != game.Floor || w.OwnSafe[p] || w.BallTrapFree[p] {
		return 0
	}
	if w.EnemySafe[p] {
		return float64(penalty) / 2
	}
	return float64(penalty)
}

func (d *dispatch) prefixContacts(m game.Mouse, s *localSearch, parent int, end game.Point) int {
	var path [localRadius + 1]game.Point
	n := int(s.localDist[parent])
	path[n] = end
	for i := n - 1; i >= 0; i-- {
		path[i] = s.point(parent)
		parent = int(s.localParent[parent])
	}
	return d.w.BallContacts(m.Position, path[:n+1])
}

type stalePocket struct {
	p     game.Point
	until int
}

const maxEscapeTurns = 16

type routeVisit struct {
	end                     game.Point
	turn, discoveries, loot int
	observed                bool
}

type lootAttempt struct {
	best, misses, turn, deferUntil int
}

type routeState struct {
	relay                                relayRun
	patrol                               patrolState
	bankRem, bankMiss                    int
	bankActive                           bool
	pursuit                              game.Point
	pursuitTurn, pursuitSteps            int
	pursuitCritical                      bool
	lootAttempts                         map[game.Point]lootAttempt
	scoutSlot                            int
	macroAvoid                           [4]stalePocket
	nextAvoid                            int
	macroPath                            []game.Point
	macroExpected                        game.Point
	macroIssued                          int
	macroGoal                            game.Point
	macroFirst                           game.Dir
	macroRem, macroTurn, macroNoProgress int
	flatUntil, flatFallbacks             int
	wasScout                             bool
	soloSince                            int
	soloActive                           bool
	soloBest, soloFront                  float64
	bagTurn, bagFailures, bagBest        int
	bagTarget, lastBag                   game.Point
	sectorVisits                         map[game.Point]int
	recentEnds                           [24]routeVisit
	discoveries, lootChanges             int
	inventory                            game.Inventory
	loopSectors                          map[game.Point]int
	escapeSteps, escapeMeasuredTurn      int
	blocked                              map[game.Point]int
	pockets                              [4]stalePocket
	nextPocket                           int
	progressTurn                         int
	progressBest                         float64
	escapeGoal                           game.Point
	hasEscapeGoal                        bool
	branchAnchor, oldAnchor, pocket      game.Point
	anchored, avoidOld                   bool
	best, checkpoint                     float64
	StallStreak, CollisionStreak         int
	skipLootUntil                        int
	lastTurn, escapeUntil, avoidUntil    int
	rotation                             int
}

func (p *Planner) syncRoutes(w *game.World) {
	if p.routes == nil || w.RoundID != p.round || p.trip != w.Expedition.Number || len(w.Mice) == 0 {
		p.routes = make(map[string]*routeState)
		p.round, p.trip = w.RoundID, w.Expedition.Number
	}
	for id := range p.routes {
		alive := false
		for _, m := range w.Mice {
			if m.ID == id && m.HP > 0 {
				alive = true
				break
			}
		}
		if !alive {
			delete(p.routes, id)
		}
	}
	center := w.Estimate.Center
	if size := w.MapSize(); size != [2]int{} {
		center = game.Point{size[0] / 2, size[1] / 2}
	}
	for _, m := range w.Mice {
		if m.HP <= 0 {
			continue
		}
		delta := m.Position.Sub(center)
		dist := math.Hypot(float64(delta[0]), float64(delta[1]))
		r := p.routes[m.ID]
		if r == nil {
			h := hashOffset
			for _, c := range m.ID {
				h = hashWord(h, uint64(c))
			}
			r = &routeState{sectorVisits: make(map[game.Point]int), progressTurn: w.TurnNo, progressBest: dist, checkpoint: dist, best: dist, lastTurn: w.TurnNo, rotation: int(h % 4)}
			r.recentEnds[w.TurnNo%len(r.recentEnds)] = routeVisit{end: m.Position, turn: w.TurnNo, observed: true}
			r.inventory = game.Inventory{Pocket: m.Pocket, Equipment: m.Equipment}
			p.routes[m.ID] = r
		}
		if !scout(m) || len(w.Confirmed) > 0 {
			r.anchored = false
		}
		if r.lastTurn == w.TurnNo {
			continue
		}
		if r.lastTurn+1 != w.TurnNo {
			r.StallStreak, r.CollisionStreak = 0, 0
			r.progressBest, r.progressTurn = dist, w.TurnNo
			r.soloActive = false
			r.bankActive = false
			r.macroPath = r.macroPath[:0]
			r.flatUntil = 0
			r.macroGoal, r.macroFirst = game.Point{}, ""
			for i := range p.macro {
				if p.macro[i].owner == r {
					p.macro[i].owner = nil
				}
			}
			r.bagFailures, r.bagTurn = 0, 0
			clear(r.lootAttempts)
			r.recentEnds = [24]routeVisit{}
			r.escapeUntil, r.hasEscapeGoal = 0, false
			r.best, r.checkpoint = dist, dist
		}
		r.lastTurn = w.TurnNo
		if len(w.Mice) != 1 || m.Pocket.Coins != 0 || len(w.Confirmed) > 0 {
			r.soloActive = false
		}
		r.observeBag(w, m)
		for q, attempt := range r.lootAttempts {
			if w.TurnNo-attempt.turn > 60 || w.Loot[q] == (game.Loot{}) {
				delete(r.lootAttempts, q)
			}
		}
		r.sectorVisits[sector(m.Position)]++
		for q, until := range r.blocked {
			if until <= w.TurnNo {
				delete(r.blocked, q)
			}
		}
		if r.progressBest-dist >= 4 {
			r.progressBest, r.progressTurn = dist, w.TurnNo
		}
		collision := false
		sent := w.LastAccepted
		if sent.RoundID == w.RoundID && sent.TurnNo == w.TurnNo-1 {
			for _, move := range w.Moves {
				if move.MouseID != m.ID || move.Reason != "collision" {
					continue
				}
				for _, action := range sent.Mice {
					if path := action.TravelPath(); action.ID == m.ID && len(path) > 0 {
						if r.blocked == nil {
							r.blocked = make(map[game.Point]int)
						}
						r.blocked[path[len(path)-1]] = w.TurnNo + 8
						collision = true
						break
					}
				}
				break
			}
		}
		if collision {
			r.CollisionStreak++
		} else {
			r.CollisionStreak = 0
		}
		period := r.observeEnd(&p.nav, w, m)
		if period >= 2 && len(r.macroPath) > 0 {
			r.yieldMacro(w.TurnNo)
		}
		if r.relay.active {
			if period >= 2 {
				r.relay.stop(w.TurnNo)
			} else {
				// Along a ring, decreasing shaft/arc distance replaces radial stall.
				r.StallStreak = 0
				continue
			}
		}
		r.StallStreak++
		r.best = min(r.best, dist)
		if r.checkpoint-r.best >= 4 {
			r.checkpoint, r.StallStreak = r.best, 0
		}
		if r.escapeUntil != 0 && w.TurnNo >= r.escapeUntil {
			r.endEscape()
			r.best, r.checkpoint = dist, dist
		} else if r.escapeUntil == 0 && (r.StallStreak >= 10 || r.CollisionStreak >= 2 || period >= 3) {
			r.pocket, r.escapeUntil = m.Position, w.TurnNo+maxEscapeTurns
			if period < 3 {
				r.pockets[r.nextPocket] = stalePocket{m.Position, w.TurnNo + 50}
				r.nextPocket = (r.nextPocket + 1) % len(r.pockets)
			}
			r.hasEscapeGoal = false
			r.oldAnchor, r.avoidOld, r.avoidUntil = r.branchAnchor, r.anchored, w.TurnNo+12
			r.anchored = false
			r.skipLootUntil = w.TurnNo + localRadius
			r.best, r.checkpoint, r.StallStreak, r.CollisionStreak = dist, dist, 0, 0
		}
	}
}

// In a blocked pocket a cheap global route can start through an unseen
// wall. Commit to the first command of a reachable local route leading out.
func sector(p game.Point) game.Point { return game.Point{p[0] / 5, p[1] / 5} }

func (r *routeState) endEscape() {
	r.hasEscapeGoal, r.escapeUntil = false, 0
	r.skipLootUntil = 0
	r.StallStreak, r.CollisionStreak = 0, 0
}

// Only discoveries local to this mouse interrupt its cycle history. A scout
// on the far side of the map can neither hide a loop nor lift its penalty.
func (r *routeState) observeEnd(n *FlatNav, w *game.World, m game.Mouse) int {
	for q, until := range r.loopSectors {
		if until <= w.TurnNo {
			delete(r.loopSectors, q)
		}
	}
	for _, q := range w.DirtyCells {
		i := n.index(q)
		if n.world == w && i >= 0 && n.cellKind[i] == game.Unknown && w.Grid[q].Kind != game.Unknown {
			delete(r.loopSectors, sector(q))
			if w.Grid[q].Kind != game.Wall && m.Position.Dist(q) <= localRadius {
				r.discoveries++
			}
		}
	}
	for _, q := range w.NewLoot {
		delete(r.loopSectors, sector(q))
		if m.Position.Dist(q) <= localRadius {
			r.lootChanges++
		}
	}
	if m.Pocket.Coins > r.inventory.Coins || m.Pocket.Cheese > r.inventory.Cheese || m.Equipment.Cap > r.inventory.Cap ||
		m.Equipment.Boots > r.inventory.Boots || m.Equipment.Armor > r.inventory.Armor || m.Equipment.Belt > r.inventory.Belt {
		r.lootChanges++
		delete(r.loopSectors, sector(m.Position))
	}
	r.inventory = game.Inventory{Pocket: m.Pocket, Equipment: m.Equipment}
	now := routeVisit{end: m.Position, turn: w.TurnNo, discoveries: r.discoveries, loot: r.lootChanges, observed: true}
	size := len(r.recentEnds)
	r.recentEnds[now.turn%size] = now
	if r.escapeUntil != 0 && r.hasEscapeGoal {
		// The committed escape already measures progress along its local
		// path. Let it resolve the obstruction before choosing another.
		return 0
	}
	// Count up to three distinct endpoints in the uninterrupted history.
	// A repeat after a pause on A is not evidence of a longer loop.
	var second game.Point
	distinct := 1
	for age := 1; age <= 20 && age <= now.turn; age++ {
		if age > 2 && r.escapeUntil != 0 {
			break
		}
		v := r.recentEnds[(now.turn-age)%size]
		if !v.observed || v.turn != now.turn-age || v.discoveries != now.discoveries || v.loot != now.loot {
			break
		}
		if v.end != now.end {
			if distinct == 1 {
				second, distinct = v.end, 2
			} else if v.end != second {
				distinct = 3
			}
			continue
		}
		if age == 1 {
			break
		}
		if age == 2 {
			if now.turn < 3 {
				break
			}
			first := r.recentEnds[(now.turn-3)%size]
			prev := r.recentEnds[(now.turn-1)%size]
			if !first.observed || first.turn != now.turn-3 || first.end != prev.end ||
				first.discoveries != now.discoveries || first.loot != now.loot {
				continue
			}
			// A waypoint beyond a moving ball can reopen every other turn.
			// Allow transit through the pair, but take a different landing
			// before trying that branch again.
			if r.blocked == nil {
				r.blocked = make(map[game.Point]int)
			}
			r.blocked[prev.end] = max(r.blocked[prev.end], now.turn+1)
			return age
		}
		if distinct < 3 {
			continue
		}
		if r.loopSectors == nil {
			r.loopSectors = make(map[game.Point]int)
		}
		for turn := v.turn; turn < now.turn; turn++ {
			r.loopSectors[sector(r.recentEnds[turn%size].end)] = now.turn + 40
		}
		return age
	}
	return 0
}

func (d *dispatch) escapeWaypoint(j *job) (game.Point, bool) {
	s, r, m := d.bypass, j.route, j.mouse
	s.build(d.nav, m, localRadius, true, m.Equipment.Cap == 0, d.trailPenalty(m))
	if r.hasEscapeGoal {
		id := d.nav.index(r.escapeGoal)
		steps := s.steps(r.escapeGoal)
		if d.nav.passable(id) {
			if steps <= 0 || !d.free(m, r.escapeGoal) ||
				r.escapeMeasuredTurn != d.w.TurnNo && steps >= r.escapeSteps {
				r.endEscape()
				return game.Point{}, false
			}
			r.escapeSteps, r.escapeMeasuredTurn = steps, d.w.TurnNo
			path := s.path(r.escapeGoal, m.Speed)
			return path[len(path)-1], true
		}
		// A newly discovered wall or pocket invalidates the branch this turn.
		r.hasEscapeGoal = false
	}
	best := int64(math.MaxInt64)
	var target game.Point
	for _, slot := range s.order[1:s.count] {
		q := s.point(int(slot))
		steps := int(s.localDist[slot])
		id := d.nav.index(q)
		if steps < m.Speed || !d.free(m, q) || !d.nav.passable(id) {
			continue
		}
		fog := d.nav.cellKind[id] == game.Unknown
		if !fog && steps < localRadius && !d.nav.frontier(id) && d.nav.distance(id) != 0 {
			continue
		}
		left := d.nav.distance(id)
		if left == unreachable {
			continue
		}
		count := r.sectorVisits[sector(q)]
		score := int64(left)*2 + int64(steps*floorCost+min(50, count)*100)
		for _, b := range r.pockets {
			if b.until > d.w.TurnNo {
				score += int64(36 * max(0, 14-b.p.Dist(q)))
			}
		}
		if len(r.loopSectors) > 0 {
			// Prefer the nearest unexplored branch off the circuit. A horizon
			// waypoint remains available when no frontier is visible yet.
			score = int64(steps*floorCost + min(50, count)*100)
			if d.cfg.EnableMacroNav {
				score += int64(q.Dist(d.nav.center)) * 2
			}
			if !fog && !d.nav.frontier(id) {
				score += 10000
			}
			if r.loopSectors[sector(q)] > d.w.TurnNo {
				score += 20000
			}
		}
		if fog {
			score -= 50
		}
		if score < best {
			best, target = score, q
		}
	}
	if best == math.MaxInt64 {
		r.endEscape()
		return game.Point{}, false
	}
	r.escapeGoal, r.hasEscapeGoal = target, true
	r.escapeSteps, r.escapeMeasuredTurn = s.steps(target), d.w.TurnNo
	path := s.path(target, m.Speed)
	return path[len(path)-1], true
}

func (r *routeState) escapeCost(q game.Point, dir int, w *game.World) int64 {
	cost := 32*max(0, 7-q.Dist(r.pocket)) + (4+dir-r.rotation)%4
	if turn, visited := w.Visits[q]; visited && w.TurnNo-turn <= 10 {
		cost += 70
	}
	return int64(cost)
}

func (n *FlatNav) frontier(i int) bool {
	if i < 0 || n.cellKind[i] != game.Floor {
		return false
	}
	for _, offset := range [...]int{-n.stride, 1, n.stride, -1} {
		j := i + offset
		if n.cellKind[j] == game.Unknown && n.passable(j) && !n.activeTraps[n.point(j)] {
			return true
		}
	}
	return false
}

// Each scout reuses its known-floor BFS and the common reverse field. First
// retain reachable assignments, then give unclaimed frontier branches to peers.
func (d *dispatch) assignBranches() {
	if len(d.w.Confirmed) > 0 || len(d.jobs) == 1 && d.jobs[0].route.escapeUntil <= d.w.TurnNo {
		return
	}
	var anchors []game.Point
	for i := range d.jobs {
		j := &d.jobs[i]
		r, m := j.route, j.mouse
		if j.macroScout && len(r.macroPath) > 0 {
			anchors = append(anchors, r.macroGoal, j.target)
		}
		if !r.anchored {
			continue
		}
		if !scout(m) || j.mode != "" && j.mode != "loot" || r.branchAnchor == m.Position ||
			j.search.steps(r.branchAnchor) < 1 || !d.nav.frontier(d.nav.index(r.branchAnchor)) ||
			d.cfg.EnableFogPocketFilter && d.nav.pocketFrontier(d.nav.index(r.branchAnchor), m.Position) {
			r.anchored = false
			continue
		}
		anchors = append(anchors, r.branchAnchor)
	}
	for i := range d.jobs {
		j := &d.jobs[i]
		r, m, s := j.route, j.mouse, j.search
		if j.mode != "" || j.spawn || !scout(m) || m.Position.Dist(d.nav.center) <= localRadius {
			continue
		}
		if !r.anchored {
			best := d.nav.distance(d.nav.index(m.Position))
			if r.escapeUntil > d.w.TurnNo {
				best = unreachable
			}
			pocketCost := best
			var fallback game.Point
			for _, slot := range s.order[1:s.count] {
				q := s.point(int(slot))
				id := d.nav.index(q)
				dist := d.nav.distance(id)
				if dist >= best || !d.nav.frontier(id) || !d.free(m, q) {
					continue
				}
				if r.avoidOld && d.w.TurnNo < r.avoidUntil && q.Dist(r.oldAnchor) < 10 {
					continue
				}
				separate := true
				for _, p := range anchors {
					if q.Dist(p) < 10 {
						separate = false
						break
					}
				}
				if !separate {
					continue
				}
				if d.cfg.EnableFogPocketFilter && d.nav.pocketFrontier(id, m.Position) {
					if dist < pocketCost {
						pocketCost, fallback = dist, q
					}
					continue
				}
				best, r.branchAnchor, r.anchored = dist, q, true
			}
			if !r.anchored && pocketCost < best {
				r.branchAnchor, r.anchored = fallback, true
			}
			if r.anchored {
				anchors = append(anchors, r.branchAnchor)
			}
		}
		if r.anchored {
			d.claim(j, "scout branch", r.branchAnchor)
		}
	}
}

// A cleared corridor can start a few cells to the side of the steepest
// descent. Look along the existing local tree for a safe continuation.
func (d *dispatch) trailWaypoint(j *job) (game.Point, bool) {
	s, n, m := j.search, d.nav, j.mouse
	start := n.distance(n.index(m.Position))
	if start == unreachable {
		return game.Point{}, false
	}
	best := int64(0)
	penalty := d.trailPenalty(m)
	var goal game.Point
	for _, slot := range s.order[1:s.count] {
		steps := int(s.localDist[slot])
		if steps < m.Speed {
			continue
		}
		q := s.point(int(slot))
		if !d.w.OwnSafe[q] {
			continue
		}
		left := n.distance(n.index(q))
		progress := int64(start) - int64(left)
		if progress < int64(steps*floorCost)/2 {
			continue
		}
		cleared := float64(steps*penalty) - s.trailCost[slot]
		if cleared < float64(penalty*steps)/2 {
			continue
		}
		score := 2*progress + int64(2*cleared)
		if score > best {
			best, goal = score, q
		}
	}
	if best == 0 {
		return game.Point{}, false
	}
	path := s.path(goal, m.Speed)
	return path[len(path)-1], true
}

// An exposed courier behind a healthy mouse can use ground cleared on the
// preceding turn. At a fresh frontier let that mouse take the first step.
func (d *dispatch) escortCouriers() {
	for i := range d.jobs {
		j := &d.jobs[i]
		m, s := j.mouse, j.search
		if d.cfg.EnablePelotonFix && len(d.w.Confirmed) == 0 && !scout(m) {
			continue // No verified trail: let the ordinary planner advance.
		}
		if j.mode != "" || j.spawn || j.macroScout || !d.cfg.EnableDualScout && m.Pocket.Cheese > 0 || (scout(m) && !d.hasMacroLeader()) || m.Equipment.Cap > 0 && !d.hasMacroLeader() ||
			len(d.w.OwnSafe) == 0 || !d.free(m, m.Position) || d.w.TurnNo-j.route.progressTurn >= 10 {
			continue
		}
		start := d.nav.distance(d.nav.index(m.Position))
		if start <= localRadius*floorCost {
			continue
		}
		var leader game.Mouse
		nearest := localRadius + 1
		for _, peer := range d.w.Mice {
			if route := d.routes[peer.ID]; route != nil && route.relay.active {
				continue
			}
			if d.hasMacroLeader() && (d.routes[peer.ID] == nil || !d.routes[peer.ID].wasScout) {
				continue
			}
			if peer.ID == m.ID || peer.HP <= 50 && peer.Equipment.Cap == 0 || !d.hasMacroLeader() && !needsSupplies(m) && !scout(peer) {
				continue
			}
			steps := s.steps(peer.Position)
			if steps < 0 || steps > nearest || steps == nearest && (leader.ID == "" || peer.ID >= leader.ID) {
				continue
			}
			if d.nav.distance(d.nav.index(peer.Position)) > start+int32(m.Speed*floorCost) {
				continue
			}
			nearest, leader = steps, peer
		}
		if nearest > localRadius {
			continue
		}
		best := int64(math.MaxInt64)
		target := m.Position
		for _, slot := range s.order[1:s.count] {
			steps := int(s.localDist[slot])
			if steps > m.Speed {
				break
			}
			q := s.point(int(slot))
			if !d.w.OwnSafe[q] || !d.free(m, q) {
				continue
			}
			left := d.nav.distance(d.nav.index(q))
			if left > start || q.Dist(leader.Position) > nearest+m.Speed {
				continue
			}
			cost := int64(left)*2 + int64(s.trailCost[slot]*4) + int64(q.Dist(leader.Position)*2)
			if cost < best {
				best, target = cost, q
			}
		}
		if target != m.Position {
			d.claim(j, "follow scout", target)
		} else if needsSupplies(m) && nearest <= m.Speed+2 && !d.w.BallDangerSoft[m.Position] {
			j.mode, j.target = "wait for scout", m.Position
		}
	}
}

func (d *dispatch) hasMacroLeader() bool {
	for i := range d.jobs {
		if d.jobs[i].macroScout {
			return true
		}
	}
	return false
}

func (r *routeState) observeBag(w *game.World, m game.Mouse) {
	if r.bagTurn != w.TurnNo-1 || w.LastAccepted.RoundID != w.RoundID || w.LastAccepted.TurnNo != r.bagTurn ||
		!slices.ContainsFunc(w.LastAccepted.Mice, func(a game.MouseAction) bool { return a.ID == m.ID }) {
		r.bagFailures = 0
		return
	}
	p := r.bagTarget
	if !w.Loot[p].Bag {
		r.bagFailures = 0
		return
	}
	inv := game.Inventory{Pocket: m.Pocket, Equipment: m.Equipment}
	dist := m.Position.Dist(p)
	if r.lastBag != p || inv != r.inventory {
		r.lastBag, r.bagBest, r.bagFailures = p, dist, 0
		return
	}
	if dist < r.bagBest {
		r.bagBest, r.bagFailures = dist, 0
		return
	}
	r.bagFailures++
	if r.bagFailures >= 2 && dist > 0 {
		if r.lootAttempts == nil {
			r.lootAttempts = make(map[game.Point]lootAttempt)
		}
		r.lootAttempts[p] = lootAttempt{turn: w.TurnNo, deferUntil: w.TurnNo + 8}
	}
}

func (d *dispatch) soloRecall(j *job) bool {
	m, r, w := j.mouse, j.route, d.w
	if m.Pocket.Coins != 0 || j.spawn || w.TurnsRemaining() < 185 || w.RoundEndAt.IsZero() {
		r.soloActive = false
		return false
	}
	radius := radial(m.Position, d.nav.center)
	if !r.soloActive || r.soloBest-radius >= 10 {
		r.soloSince, r.soloBest, r.soloFront, r.soloActive = w.TurnNo, radius, radius, true
	}
	for _, slot := range j.search.order[:j.search.count] {
		q := j.search.point(int(slot))
		steps := int(j.search.localDist[slot])
		if l, ok := w.Loot[q]; ok && steps <= 2*m.Speed && q != m.Position && l.LastSeenTurn+d.cfg.LootMaxAge >= w.TurnNo {
			if detour, ok := d.detour(j, q); ok && d.lootValue(m, q, detour) > 0 {
				return false
			}
		}
		if radial(q, d.nav.center) <= r.soloFront-10 && d.nav.strictFrontier(d.nav.index(q)) {
			r.soloSince, r.soloFront = w.TurnNo, radial(q, d.nav.center)
		}
	}
	if len(r.macroPath) > 0 {
		if f := radial(r.macroGoal, d.nav.center); f <= r.soloFront-10 {
			r.soloSince, r.soloFront = w.TurnNo, f
		}
	}
	return w.TurnNo-r.soloSince >= 60
}

// Reserve a whole connected uncertain sweep, including an ally holding
// position there. Two different landing cells can still share the same ball.
func (d *dispatch) reserveSoft(start game.Point, path []game.Point) {
	if len(d.w.BallDangerSoft) == 0 {
		return
	}
	var queue []game.Point
	add := func(p game.Point) {
		if !d.w.BallDangerSoft[p] || d.sharedSoft[p] {
			return
		}
		if d.sharedSoft == nil {
			d.sharedSoft = make(map[game.Point]bool)
		}
		d.sharedSoft[p] = true
		queue = append(queue, p)
	}
	if len(path) == 0 {
		add(start)
	}
	for _, p := range path {
		add(p)
	}
	for i := 0; i < len(queue); i++ {
		for _, dir := range game.Directions {
			add(queue[i].Add(dir.Delta()))
		}
	}
}
func (d *dispatch) sharedRisk(m game.Mouse, p game.Point) bool {
	return m.HP <= 75 && m.Equipment.Cap == 0 && d.sharedSoft[p]
}

// Follow the scout's last completed walk. Shortest paths alone can take the
// inside of a bend through untested tiles; rank the actual verified trail.
func (d *dispatch) followClearedSteps() {
	w := d.w
	surveying := len(w.Confirmed) == 0
	sent := w.LastAccepted
	if sent.RoundID != w.RoundID || sent.TurnNo != w.TurnNo-1 {
		return
	}
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if surveying && d.cfg.EnablePelotonFix && !scout(m) {
			continue
		}
		if j.mode != "" || j.macroScout || j.spawn || j.route.StallStreak >= 8 {
			continue
		}
		if !surveying && (m.Equipment.Cap > 0 || m.Pocket.Cheese > 0 || m.HP > 50 && m.Pocket.Coins < 3 || m.Position.Dist(w.Confirmed[0]) <= 3*m.Speed) {
			continue
		}
		best := -1
		var target game.Point
		for _, a := range sent.Mice {
			r := d.routes[a.ID]
			trail := a.TravelPath()
			if r == nil || r.relay.active || surveying && !r.wasScout || a.ID == m.ID || len(trail) == 0 {
				continue
			}
			prev := r.recentEnds[(w.TurnNo-1)%len(r.recentEnds)]
			if !prev.observed || prev.turn != w.TurnNo-1 || !slices.ContainsFunc(w.Moves, func(move game.MoveResult) bool {
				return move.MouseID == a.ID && move.Completed && move.Steps == len(trail)
			}) {
				continue
			}
			for k, q := range trail {
				dist := j.search.steps(q)
				if dist <= 0 || dist > 2*m.Speed || !w.OwnSafe[q] || !d.free(m, q) || d.targets[q] {
					continue
				}
				// A trail behind the follower should not send it back outside.
				if radial(q, d.nav.center) > radial(m.Position, d.nav.center)+float64(m.Speed) {
					continue
				}
				path := j.search.path(q, m.Speed)
				if !d.safePath(j, path) {
					continue
				}
				end := path[len(path)-1]
				if !w.OwnSafe[end] || d.ends[end] != "" || d.targets[end] {
					continue
				}
				fresh := 0
				for _, step := range path {
					if !w.OwnSafe[step] {
						fresh++
					}
				}
				// Stay behind the moving scout. Do not run back to an old landing
				// when a peer stopped for loot or returned along the same branch.
				progress := int(d.nav.distance(d.nav.index(m.Position)) - d.nav.distance(d.nav.index(end)))
				forward := end.Dist(trail[len(trail)-1]) < m.Position.Dist(trail[len(trail)-1])
				if !forward || progress <= 0 && (!surveying || r.macroGoal.Dist(end) >= r.macroGoal.Dist(m.Position)) || !surveying && fresh > 1 {
					continue
				}
				score := 80 + k + min(progress/floorCost, m.Speed) - 10*fresh - 2*max(0, dist-m.Speed)
				if w.Loot[end].Coins > 0 || w.Loot[end].Cheese > 0 {
					score += 12
				}
				if score > best {
					best, target = score, end
				}
			}
		}
		if best >= 0 {
			d.claim(j, "follow scout", target)
		}
	}
}

// A hatch can wound the scout, changing its role before we see the result.
// Only the verified walk before the triggering step is evidence this turn.
func (d *dispatch) trapPrefix(peer game.Mouse) []game.Point {
	w := d.w
	cmd := w.LastAccepted
	if cmd.RoundID != w.RoundID || cmd.TurnNo != w.TurnNo-1 || peer.Equipment.Cap > 0 || peer.Pocket.Coins >= 2 {
		return nil
	}
	for _, a := range cmd.Mice {
		if a.ID != peer.ID || a.Target != "" {
			continue
		}
		for _, mv := range w.Moves {
			if mv.MouseID != peer.ID || mv.Completed || mv.Reason != "trap" || mv.Steps < 2 || mv.Steps > len(a.Path) ||
				mv.Requested != 0 && mv.Requested != len(a.Path) || mv.Alive != nil && !*mv.Alive ||
				mv.Position == nil || *mv.Position != peer.Position || a.Path[mv.Steps-1] != peer.Position {
				continue
			}
			prefix := a.Path[:mv.Steps-1]
			for i, q := range prefix {
				if q.Dist(a.Path[i+1]) != 1 || q == peer.Position {
					return nil
				}
			}
			return prefix
		}
	}
	return nil
}

func (d *dispatch) assignPeloton() {
	w, s := d.w, d.bypass
	extra := make(map[game.Point]bool)
	var leaders []game.Point
	for _, peer := range w.Mice {
		if peer.HP <= 0 {
			continue
		}
		prefix := d.trapPrefix(peer)
		if !scout(peer) && len(prefix) == 0 {
			continue
		}
		for _, q := range prefix {
			extra[q] = true
		}
		leaders = append(leaders, peer.Position)
	}
	if len(leaders) == 0 || len(extra)+len(w.OwnSafe) == 0 {
		return
	}
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if j.mode != "" || j.spawn || j.macroScout || scout(m) || m.Speed <= 0 || j.route.StallStreak >= 8 || j.route.escapeUntil > w.TurnNo {
			continue
		}
		start := d.nav.distance(d.nav.index(m.Position))
		// A wounded mouse may contribute its own partial walk, but cannot
		// turn itself into a leader.
		if len(leaders) == 1 && leaders[0] == m.Position {
			continue
		}
		s.sharedSoft = d.sharedSoft
		s.buildFiltered(d.nav, m, m.Speed, false, true, false, extra)
		s.sharedSoft = nil
		best := 0
		var path []game.Point
		for _, slot := range s.order[1:s.count] {
			q := s.point(int(slot))
			left := d.nav.distance(d.nav.index(q))
			progress := max(0, int(start-left))
			for _, p := range leaders {
				dist := m.Position.Dist(p)
				if dist == 0 || dist > localRadius || d.nav.distance(d.nav.index(p)) > start {
					continue
				}
				if gain := dist - q.Dist(p); gain > 0 {
					progress = max(progress, gain*floorCost+1)
				}
			}
			if progress <= best || d.targets[q] || !d.canLand(m, q) || d.trappedByNextSweep(m, q, s.crossed[slot]) {
				continue
			}
			candidate := s.path(q, m.Speed)
			if d.safePath(j, candidate) && d.unthreatenedLanding(m, candidate) {
				path, best = candidate, progress
			}
		}
		if len(path) > 0 {
			j.action.Path = path
			d.claim(j, "peloton", path[len(path)-1])
			d.move(i)
		}
	}
}
