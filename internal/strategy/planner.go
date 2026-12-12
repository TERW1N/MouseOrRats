package strategy

import (
	"cmp"
	"context"
	"math"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/world"
)

type Planner struct {
	routes map[string]*routeState
	round  string
	trip   int
	nav    FlatNav
	local  []localSearch
	bypass localSearch
}

type job struct {
	route            *routeState
	mouse            game.Mouse
	search           *localSearch
	spawn, returning bool
	claimed          bool
	mode             string
	target           game.Point
	action           game.MouseAction
}

type dispatch struct {
	routes     map[string]*routeState
	w          *game.World
	cfg        game.Config
	nav        *FlatNav
	bypass     *localSearch
	fieldReady bool
	jobs       []job
	ends       map[game.Point]string
	targets    map[game.Point]bool
	leader     []game.Point
	result     game.TickDecision
}

func (p *Planner) Decide(ctx context.Context, w *game.World, cfg game.Config) game.TickDecision {
	d := dispatch{w: w, cfg: cfg, nav: &p.nav, bypass: &p.bypass, ends: make(map[game.Point]string), targets: make(map[game.Point]bool),
		result: game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{}}, Goals: make(map[string]game.Goal)}}
	p.syncRoutes(w)
	d.routes = p.routes
	if len(w.Mice) == 0 {
		return d.result
	}
	if len(w.Enemy) > 0 && w.DashHits == nil {
		// Direct callers may supply an arena without the tracker's hazard
		// projection. Keep that one-turn projection local to this decision.
		snapshot := *w
		d.w = &snapshot
		world.ProjectDashes(d.w)
	}
	for _, m := range w.Mice {
		if m.HP > 0 {
			d.ends[m.Position] = m.ID
		}
	}
	for _, e := range w.Enemy {
		d.ends[e.Position] = "enemy/" + e.ID
	}
	fallback := d.fallback()
	if ctx.Err() != nil {
		return fallback
	}
	p.nav.sync(w, cfg)
	p.nav.wave(ctx, w)
	if ctx.Err() != nil {
		return fallback
	}
	d.fieldReady = true
	if len(p.local) < len(w.Mice) {
		p.local = make([]localSearch, len(w.Mice))
	}
	longest, cargo := 0, 0
	defending := false
	for i, m := range w.Mice {
		if m.HP <= 0 {
			continue
		}
		cargo += m.Pocket.Coins
		state := w.MouseSpawn[m.ID]
		j := job{route: p.routes[m.ID], mouse: m, search: &p.local[i], spawn: m.ImmunityTurns == 0 &&
			(state == game.SpawnInside || state == game.SpawnUnknown && w.Grid[m.Position].Kind == game.Spawn)}
		if r := j.route; r.hasEscapeGoal {
			id := p.nav.index(r.escapeGoal)
			if !p.nav.passable(id) {
				r.hasEscapeGoal = false
			}
		}
		cost := p.nav.distance(p.nav.index(m.Position))
		travel := 0.0
		if cost < unreachable {
			travel = float64(cost) / float64(floorCost*max(1, m.Speed))
			longest = max(longest, int(math.Ceil(travel))+max(0, w.TurnNo-j.route.progressTurn-10))
		}
		threshold := cfg.CarryThreshold
		if m.Equipment.Belt > 0 {
			threshold = cfg.BeltCarryThreshold
		}
		j.returning = len(w.Confirmed) > 0 && (m.Pocket.Coins >= threshold ||
			float64(w.TurnsRemaining()) <= travel+float64(cfg.SafetyMargin))
		hard := w.BallDangerHard[m.Position]
		escape := len(fallback.Mice[len(d.jobs)].Path) > 0
		j.action, j.mode = d.defense(m, escape)
		defending = defending || game.BallDamage(hard, m.Equipment.Cap) > 0
		if j.mode != "" {
			j.target = m.Position
			defending = true
		} else {
			j.search.build(&p.nav, m, localRadius, j.spawn, false, d.trailPenalty(m))
		}
		d.jobs = append(d.jobs, j)
	}
	if ctx.Err() != nil {
		return fallback
	}
	e, k := w.Expedition, len(d.jobs)
	if !defending && cfg.EnableRecall && k > 0 && k <= 2 && k < cfg.RecallThreshold && len(w.Confirmed) > 0 && e.Rate > 0 &&
		e.Completed > 0 && !w.RoundEndAt.IsZero() && w.TurnsRemaining() >= 5+int(math.Ceil(e.AverageTurns)) &&
		e.Rate*float64(longest) > float64(15*cargo+k)+0.005*float64(e.Score*k) {
		d.result.Recall = true
		for _, j := range d.jobs {
			d.result.Goals[j.mouse.ID] = game.Goal{Mode: "recall", Target: j.mouse.Position}
		}
		return d.result
	}
	d.matchNearby(true)
	d.matchNearby(false)
	d.allocateLoot()
	d.escortCouriers()
	d.assignBranches()
	for i := range d.jobs {
		if ctx.Err() != nil {
			return fallback
		}
		d.move(i)
	}
	if ctx.Err() != nil {
		return fallback
	}
	return d.result
}

// The order of simultaneous hits is unknown. One armor charge absorbs one
// hit; budget for the largest damage that can get through that charge.
func incoming(hits [4]int, facing game.Dir, armored bool) int {
	total, least := 0, 50
	for i, count := range hits {
		if count == 0 {
			continue
		}
		damage := 30
		switch {
		case game.Directions[i] == facing:
			damage = 50
		case game.Directions[(i+2)%4] == facing:
			damage = 20
		}
		total += count * damage
		least = min(least, damage)
	}
	if armored && total > 0 {
		total -= least
	}
	return total
}

func (d *dispatch) dashDamage(m game.Mouse, p game.Point, facing game.Dir) int {
	if m.ImmunityTurns > 0 || len(d.w.DashHits) == 0 {
		return 0
	}
	return incoming(d.w.DashHits[p], facing, m.Equipment.Armor > 0)
}

// A coarse danger flag alone cannot certify a landing. With hit directions
// the scorer can compare the approaches that actually reach it.
func (d *dispatch) noSafeFacing(m game.Mouse, p game.Point) bool {
	if m.ImmunityTurns > 0 || !d.w.DashDanger[p] {
		return false
	}
	hits := d.w.DashHits[p]
	if hits == ([4]int{}) {
		return true
	}
	for _, dir := range game.Directions {
		if incoming(hits, dir, m.Equipment.Armor > 0) < m.HP {
			return false
		}
	}
	return true
}

func (d *dispatch) defense(m game.Mouse, escape bool) (game.MouseAction, string) {
	w, p := d.w, m.Position
	mustLeave := w.UnsafeStop(p) || w.BallParking[p] > 0 && m.Equipment.Cap == 0 && escape
	return defend(m, w.DashHits[p], w.BallDangerHard[p], mustLeave)
}

func defend(m game.Mouse, hits [4]int, hardBallHits int, mustLeave bool) (game.MouseAction, string) {
	if m.ImmunityTurns > 0 {
		hits = [4]int{}
	}
	enemyDmg := incoming(hits, m.Facing, m.Equipment.Armor > 0)
	if mustLeave && enemyDmg < m.HP {
		return game.MouseAction{}, ""
	}
	ballDmg := game.BallDamage(hardBallHits, m.Equipment.Cap)
	standDmg := enemyDmg + ballDmg
	if standDmg >= m.HP {
		for k := 1; k <= min(2, m.Pocket.Cheese); k++ {
			if min(100, m.HP+50*k) > standDmg {
				return game.MouseAction{Heal: k}, "heal"
			}
		}
		best, facing := m.HP, game.Dir("")
		for _, dir := range game.Directions {
			if dmg := incoming(hits, dir, m.Equipment.Armor > 0) + ballDmg; dmg < best {
				best, facing = dmg, dir
			}
		}
		if facing != "" {
			return game.MouseAction{Facing: facing}, "face threat"
		}
	}
	if standDmg == 0 && m.Pocket.Cheese > 0 {
		if m.HP <= 25 && m.Equipment.Cap == 0 && m.Pocket.Cheese >= 2 {
			return game.MouseAction{Heal: 2}, "heal"
		}
		if m.HP <= 50 || m.HP <= 75 && m.Equipment.Cap == 0 && (m.Pocket.Coins >= 2 || m.Pocket.Cheese >= 2) {
			return game.MouseAction{Heal: 1}, "heal"
		}
	}
	return game.MouseAction{}, ""
}

func (d *dispatch) canLand(m game.Mouse, p game.Point) bool {
	id := d.ends[p]
	if r := d.routes[m.ID]; r != nil && p != m.Position && r.blocked[p] > d.w.TurnNo {
		return false
	}
	avoidDash := m.Pocket.Coins >= 2 || m.Equipment.Cap == 0 && d.w.BallDangerHard[m.Position] > 0
	if id != "" && id != m.ID || d.w.UnsafeStop(p) || game.BallDamage(d.w.BallDangerHard[p], m.Equipment.Cap) > 0 {
		return false
	}
	// A caller with just the coarse danger mask has no direction to score.
	return !avoidDash || m.ImmunityTurns > 0 || !d.w.DashDanger[p] || d.w.DashHits[p] != ([4]int{})
}

// Keep exposed courier destinations out of long-range assignments. A local
// prefix may still break through a survivable hit when the bypass is long.
func (d *dispatch) free(m game.Mouse, p game.Point) bool {
	if !d.canLand(m, p) {
		return false
	}
	if m.Pocket.Coins < 2 || d.dashDamage(m, p, m.Facing) == 0 {
		return true
	}
	r := d.routes[m.ID]
	return r != nil && r.escapeUntil > d.w.TurnNo
}

func (d *dispatch) claim(j *job, mode string, p game.Point) {
	j.mode, j.target, j.claimed = mode, p, true
	d.targets[p] = true
	if steps := j.search.steps(p); steps >= 0 && steps <= j.mouse.Speed {
		d.ends[p] = j.mouse.ID
	}
}

func (d *dispatch) release(j *job) {
	if j.claimed {
		delete(d.targets, j.target)
		if j.target != j.mouse.Position && d.ends[j.target] == j.mouse.ID {
			delete(d.ends, j.target)
		}
		j.claimed = false
	}
}

// Augmenting paths preserve the only exit available to a constrained mouse.
// Spawn-room mouths use the same matching with known-floor destinations.
func (d *dispatch) matchNearby(spawn bool) {
	options := make([][]game.Point, len(d.jobs))
	var mice []int
	for i := range d.jobs {
		j := &d.jobs[i]
		if j.mode != "" || j.spawn != spawn || !spawn && !j.returning {
			continue
		}
		m, s := j.mouse, j.search
		if spawn {
			// With a proven exit in the local tree, advance to that exit
			// even when a rear mouse needs two turns to cross the room.
			rankLimit := outwardFog
			for _, slot := range s.order[1:s.count] {
				if s.crossed[slot] && d.w.Grid[s.point(int(slot))].Kind != game.Unknown {
					rankLimit = confirmedOutside
					break
				}
			}
			for _, id := range s.order[1:s.count] {
				if int(s.localDist[id]) > m.Speed {
					break
				}
				p := s.point(int(id))
				if d.spawnGoalRank(j, p) <= rankLimit && d.free(m, p) && d.safePath(j, s.path(p, m.Speed)) {
					options[i] = append(options[i], p)
				}
			}
			slices.SortStableFunc(options[i], func(a, b game.Point) int {
				return d.compareSpawnGoals(j, a, b)
			})
		} else {
			for _, p := range d.w.Confirmed {
				if steps := s.steps(p); steps >= 0 && steps <= m.Speed && d.free(m, p) && !d.targets[p] {
					options[i] = append(options[i], p)
				}
			}
			slices.SortStableFunc(options[i], func(a, b game.Point) int { return cmp.Compare(s.steps(a), s.steps(b)) })
		}
		if len(options[i]) > 0 {
			mice = append(mice, i)
		}
	}
	if len(mice) == 0 {
		return
	}
	if !spawn {
		slices.SortStableFunc(mice, func(a, b int) int {
			return cmp.Compare(d.jobs[a].search.steps(options[a][0]), d.jobs[b].search.steps(options[b][0]))
		})
	}
	owners := make(map[game.Point]int)
	var match func(int, map[game.Point]bool) bool
	match = func(i int, seen map[game.Point]bool) bool {
		if spawn {
			// Preserve a peer's deep landing when this mouse can already
			// claim an equally visible free cell of its own.
			for _, p := range options[i] {
				if d.w.Grid[p].Kind == game.Unknown {
					break
				}
				if _, taken := owners[p]; !taken && !seen[p] {
					owners[p] = i
					return true
				}
			}
		}
		for _, p := range options[i] {
			if seen[p] {
				continue
			}
			seen[p] = true
			if other, taken := owners[p]; !taken || match(other, seen) {
				owners[p] = i
				return true
			}
		}
		return false
	}
	for _, i := range mice {
		match(i, make(map[game.Point]bool))
	}
	mode := "exit"
	if spawn {
		mode = "leave spawn"
	}
	for p, i := range owners {
		d.claim(&d.jobs[i], mode, p)
	}
}

type lootClaim struct {
	urgency      int
	mouse, steps int
	p            game.Point
	score        float64
}

func (d *dispatch) detour(j *job, p game.Point) (float64, bool) {
	steps := j.search.steps(p)
	from, to := d.nav.distance(d.nav.index(j.mouse.Position)), d.nav.distance(d.nav.index(p))
	if steps < 0 || from == unreachable || to == unreachable {
		return 0, false
	}
	return float64(int32(steps*floorCost)+to-from) / floorCost, true
}

func (d *dispatch) allocateLoot() {
	var claims []lootClaim
	for i := range d.jobs {
		j := &d.jobs[i]
		if j.mode != "" || j.spawn || j.returning && (j.mouse.Pocket.Cheese >= 2 || j.mouse.Equipment.Cap > 0) {
			continue
		}
		consider := func(p game.Point) {
			if d.targets[p] || d.w.Grid[p].Kind == game.Spawn || !d.free(j.mouse, p) {
				return
			}
			detour, ok := d.detour(j, p)
			if !ok || p == j.mouse.Position || d.w.BallDangerHard[p] != 0 || d.noSafeFacing(j.mouse, p) {
				return
			}
			loot := d.w.Loot[p]
			reserve := j.mouse.Pocket.Cheese == 0 && j.mouse.Equipment.Cap == 0 &&
				((loot.Cheese > 0 || loot.Cap > 0) && detour <= 8 || unknownBag(loot) && detour <= 4)
			reserve = reserve || j.mouse.Equipment.Cap == 0 && j.mouse.Pocket.Cheese == 1 && loot.Cheese > 0 && detour <= 2
			if (j.returning || j.route != nil && j.route.skipLootUntil > d.w.TurnNo) && !(reserve || needsSupplies(j.mouse) && survivalLoot(d.w.Loot[p], detour)) {
				return
			}
			value := d.lootValue(j.mouse, p, detour)
			if value > 0 {
				steps := j.search.steps(p)
				l := d.w.Loot[p]
				urgency := 0
				if reserve {
					urgency = 1
				}
				if needsSupplies(j.mouse) && survivalLoot(l, detour) {
					urgency = 2
					if l.Cheese > 0 || l.Cap > 0 {
						urgency = 3
					}
				}
				price := max(1, detour+1) + float64(steps)/10
				if !scout(j.mouse) && d.cfg.UnwalkedPenalty > 0 {
					price += 0.5 * float64(j.search.trailCost[j.search.slot(p)]) / float64(d.cfg.UnwalkedPenalty)
				}
				claims = append(claims, lootClaim{urgency, i, steps, p, value / price})
			}
		}
		if len(d.w.Loot) < j.search.count {
			for p := range d.w.Loot {
				consider(p)
			}
		} else {
			for _, slot := range j.search.order[:j.search.count] {
				p := j.search.point(int(slot))
				if _, ok := d.w.Loot[p]; ok {
					consider(p)
				}
			}
		}
	}
	slices.SortFunc(claims, func(a, b lootClaim) int {
		if k := cmp.Compare(b.urgency, a.urgency); k != 0 {
			return k
		}
		if k := cmp.Compare(b.score, a.score); k != 0 {
			return k
		}
		if k := cmp.Compare(a.steps, b.steps); k != 0 {
			return k
		}
		if a.mouse != b.mouse {
			return cmp.Compare(a.mouse, b.mouse)
		}
		if a.p.Less(b.p) {
			return -1
		}
		if b.p.Less(a.p) {
			return 1
		}
		return 0
	})
	for _, c := range claims {
		if j := &d.jobs[c.mouse]; j.mode == "" && !d.targets[c.p] {
			d.claim(j, "loot", c.p)
		}
	}
}

func (d *dispatch) lootValue(m game.Mouse, p game.Point, detour float64) float64 {
	l, ok := d.w.Loot[p]
	age := d.w.TurnNo - l.LastSeenTurn
	if !ok || age > d.cfg.LootMaxAge {
		return 0
	}
	if l.Bag && d.w.BagBlocked[m.ID][p] == m.InventorySig() {
		if l.Loose == nil {
			return 0
		}
		l.Bag, l.Pocket, l.Equipment = false, l.Loose.Pocket, l.Loose.Equipment
	}
	confirmed := len(d.w.Confirmed) > 0
	v := 0.0
	w := d.cfg.Weights
	coins, cheese := 5, 2
	if m.Equipment.Belt > 0 {
		coins, cheese = 7, 4
	}
	wounded := needsSupplies(m)
	if wounded && !survivalLoot(l, detour) && detour > 0 && !d.w.OwnSafe[p] {
		return 0
	}
	if l.Bag {
		eligible := m.Equipment.Boots == 0 && detour <= 14 || m.Equipment.Boots > 0 && detour <= 6 &&
			(m.Equipment.Belt == 0 || m.Equipment.Cap == 0 || m.Equipment.Armor == 0 || m.Pocket.Coins < coins)
		if wounded && (l.Cap > 0 || unknownBag(l)) && detour <= 12 {
			eligible = true
		}
		if wounded && !confirmed && detour > 12 && l.Boots == 0 {
			eligible = false
		}
		if eligible {
			v += w.Bag
		} else if l.Loose != nil {
			l.Pocket, l.Equipment = l.Loose.Pocket, l.Loose.Equipment
		} else {
			return 0
		}
	}
	if confirmed || detour <= 4 {
		threshold := d.cfg.CarryThreshold
		if m.Equipment.Belt > 0 {
			threshold = d.cfg.BeltCarryThreshold
		}
		full := m.Pocket.Coins >= threshold || m.Pocket.Coins >= 3 && m.HP <= 50 && m.Equipment.Cap == 0
		if confirmed || !full || detour <= 0 || d.w.OwnSafe[p] {
			v += w.Coins * float64(min(l.Coins, max(0, coins-m.Pocket.Coins)))
		}
		if l.Belt > 0 && m.Equipment.Belt == 0 {
			v += w.Belt
		}
		if l.Armor > 0 && m.Equipment.Armor == 0 {
			v += w.Armor
		}
	}
	if l.Cap > 0 && m.Equipment.Cap == 0 && (confirmed || detour <= 4 || wounded && detour <= 12) {
		v += w.Cap
	}
	if wounded && detour <= 16 {
		boost := 2.5
		if m.Pocket.Coins >= 2 {
			boost = 4
		}
		v += boost * w.Cheese * float64(min(l.Cheese, cheese-m.Pocket.Cheese))
	} else if confirmed || detour <= 8 && (m.HP <= 75 || m.Pocket.Cheese == 0) {
		v += w.Cheese * float64(min(l.Cheese, max(0, cheese-m.Pocket.Cheese)))
	}
	if l.Boots > 0 && m.Equipment.Boots == 0 && (confirmed || detour <= 20) {
		v += w.Boots
	}
	return v * math.Pow(.9, float64(max(0, age)))
}

func (d *dispatch) nearest(j *job, cells []game.Point) (game.Point, bool) {
	best := math.MaxInt
	var target game.Point
	for _, p := range cells {
		steps := j.search.steps(p)
		if steps < 0 || d.targets[p] || !d.free(j.mouse, p) {
			continue
		}
		if steps < best || steps == best && p.Less(target) {
			target, best = p, steps
		}
	}
	return target, best != math.MaxInt
}

// In a divided exit zone the geometrically closest cell can be behind a
// wall. Descend the existing field to one reachable source, then flood only
// its connected part of the exit square. This never launches another wave.
func (d *dispatch) farLanding(m game.Mouse) (game.Point, bool) {
	n := d.nav
	movement := d.w.StepsFor(m)
	crossed := false
	i := n.index(m.Position)
	cost := n.distance(i)
	if cost == unreachable || cost <= localRadius*floorCost {
		return game.Point{}, false
	}
	offsets := [4]int{-n.stride, 1, n.stride, -1}
	for cost > 0 {
		next := -1
		for _, step := range offsets {
			j := i + step
			if n.mouseStep(movement, n.point(i), n.point(j), j, crossed) && n.distance(j) == cost-n.entryCost(j) {
				next = j
				break
			}
		}
		if next < 0 {
			return game.Point{}, false
		}
		i, cost = next, n.distance(next)
		crossed = crossed || movement.OutsideAt(n.point(i))
	}
	source := n.point(i)
	lo, hi := game.ExitBounds(n.goals)
	if hi[0]-lo[0] >= game.ExitSize || hi[1]-lo[1] >= game.ExitSize {
		return source, true
	}
	slot := func(p game.Point) int { return (p[1]-lo[1])*game.ExitSize + p[0] - lo[0] }
	var reached [game.ExitSize * game.ExitSize]bool
	var queue [game.ExitSize * game.ExitSize]game.Point
	reached[slot(source)], queue[0] = true, source
	for head, tail := 0, 1; head < tail; head++ {
		p := queue[head]
		for _, dir := range game.Directions {
			q := p.Add(dir.Delta())
			if q[0] < lo[0] || q[0] > hi[0] || q[1] < lo[1] || q[1] > hi[1] || reached[slot(q)] {
				continue
			}
			if n.mouseStep(movement, p, q, n.index(q), crossed) {
				reached[slot(q)], queue[tail] = true, q
				tail++
			}
		}
	}
	best := math.MaxInt
	var target game.Point
	for _, p := range n.goals {
		if reached[slot(p)] && !d.targets[p] && d.free(m, p) && p.Dist(source) < best {
			target, best = p, p.Dist(source)
		}
	}
	if best == math.MaxInt {
		return source, true
	}
	return target, true
}

func (d *dispatch) destination(j *job) {
	m, n := j.mouse, d.nav
	if len(d.w.Confirmed) > 0 {
		mode := "approach"
		if j.returning {
			mode = "exit"
		}
		if p, ok := d.nearest(j, d.w.Confirmed); ok {
			d.claim(j, mode, p)
			return
		}
		if p, ok := d.nearest(j, n.goals[len(d.w.Confirmed):]); ok {
			if j.returning {
				mode = "check candidate"
			}
			d.claim(j, mode, p)
			return
		}
		// Beyond the local tree, allocate landing cells connected to the
		// particular source reached by this mouse's shortest route.
		if j.returning {
			if p, ok := d.farLanding(m); ok {
				if !slices.Contains(d.w.Confirmed, p) {
					mode = "check candidate"
				}
				d.claim(j, mode, p)
				return
			}
		}
		if n.distance(n.index(m.Position)) <= localRadius*floorCost {
			var parking []game.Point
			for _, p := range d.w.Confirmed {
				for _, dir := range game.Directions {
					q := p.Add(dir.Delta())
					if !slices.Contains(d.w.Confirmed, q) {
						parking = append(parking, q)
					}
				}
			}
			if p, ok := d.nearest(j, parking); ok {
				d.claim(j, "queue", p)
				return
			}
		}
		j.mode, j.target = mode, n.center
		return
	}
	j.mode, j.target = "search center", n.center
	if m.Position.Dist(n.center) > localRadius {
		return
	}
	// Choose an actual reachable landing in the exit square. When a wall
	// separates the mouse from the square, follow the topology field around it.
	best, fewest := math.MaxInt, math.MaxInt
	for _, target := range n.goals {
		if _, tried := d.w.Visits[target]; tried || d.targets[target] || !d.free(m, target) {
			continue
		}
		steps := j.search.steps(target)
		if steps < 1 {
			continue
		}
		dist := target.Dist(n.center)
		if dist < best || dist == best && steps < fewest {
			j.target, best, fewest = target, dist, steps
		}
	}
	if best != math.MaxInt {
		d.claim(j, "search center", j.target)
	}
}

// The current cell is deliberately absent from path. A mouse may escape a
// confirmed sweep, and allies may cross in transit even at a reserved landing.
func (d *dispatch) safePath(j *job, path []game.Point) bool {
	if len(path) == 0 || !d.canLand(j.mouse, path[len(path)-1]) {
		return false
	}
	if game.BallDamage(d.w.BallContacts(j.mouse.Position, path), j.mouse.Equipment.Cap) > 0 {
		return false
	}
	movement := d.w.StepsFor(j.mouse)
	from, crossed := j.mouse.Position, false
	for i, p := range path {
		if !movement.CanStep(from, p, crossed) || d.w.StepHazard(p, j.mouse.Equipment.Cap) ||
			d.w.Grid[p].Kind == game.Unknown && (i+1 < len(path) || d.blockedFog(p)) {
			return false
		}
		from, crossed = p, crossed || movement.OutsideAt(p)
	}
	return true
}

func (d *dispatch) move(index int) {
	j := &d.jobs[index]
	m := j.mouse
	if j.action.Heal == 0 && j.action.Facing == "" && m.Speed > 0 {
		if j.spawn {
			j.action.Path = d.leaveSpawn(j)
		} else {
			if j.mode == "" {
				d.destination(j)
			}
			if j.target != m.Position || !d.free(m, m.Position) || j.mode == "search center" || j.mode == "loot" {
				j.action.Path = d.gradient(j, index)
			}
		}
		if len(j.action.Path) == 0 && j.action.Facing == "" && (!d.free(m, m.Position) || d.dashDamage(m, m.Position, m.Facing) > 0) {
			j.action.Path = d.escapePath(m, nil)
			if j.spawn && len(j.action.Path) > 0 {
				j.target = j.action.Path[len(j.action.Path)-1]
			}
		}
	}
	if d.ends[j.target] == m.ID {
		delete(d.ends, j.target)
	}
	if j.mode == "" || len(j.action.Path) == 0 && j.action.Facing == "" && j.target != m.Position {
		d.release(j)
		j.mode, j.target = "wait", m.Position
	}
	if index == 0 {
		d.leader = j.action.Path
	}
	end := m.Position
	if len(j.action.Path) > 0 {
		end = j.action.Path[len(j.action.Path)-1]
	}
	delete(d.ends, m.Position)
	d.ends[end] = m.ID
	j.action.ID = m.ID
	d.result.Mice = append(d.result.Mice, j.action)
	d.result.Goals[m.ID] = game.Goal{Mode: j.mode, Target: j.target}
}
