package strategy

import (
	"cmp"
	"context"
	"math"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/sim/v11"
	"datsescape/internal/sim/v11/world"
)

type Planner struct {
	nav    FlatNav
	local  []localSearch
	bypass localSearch
}

type job struct {
	mouse            game.Mouse
	search           *localSearch
	spawn, returning bool
	mode             string
	target           game.Point
	action           game.MouseAction
}

type dispatch struct {
	w       *game.World
	cfg     game.Config
	nav     *FlatNav
	bypass  *localSearch
	jobs    []job
	ends    map[game.Point]string
	targets map[game.Point]bool
	leader  []game.Point
	result  game.TickDecision
}

func (p *Planner) Decide(ctx context.Context, w *game.World, cfg game.Config) game.TickDecision {
	d := dispatch{w: w, cfg: cfg, nav: &p.nav, bypass: &p.bypass, ends: make(map[game.Point]string), targets: make(map[game.Point]bool),
		result: game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{}}, Goals: make(map[string]game.Goal)}}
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
		j := job{mouse: m, search: &p.local[i], spawn: w.Grid[m.Position].Kind == game.Spawn && m.ImmunityTurns == 0}
		cost := p.nav.distance(p.nav.index(m.Position))
		travel := 0.0
		if cost < unreachable {
			travel = float64(cost) / float64(floorCost*max(1, m.Speed))
			longest = max(longest, int(math.Ceil(travel)))
		}
		threshold := cfg.CarryThreshold
		if m.Equipment.Belt > 0 {
			threshold = cfg.BeltCarryThreshold
		}
		j.returning = len(w.Confirmed) > 0 && (m.Pocket.Coins >= threshold ||
			float64(w.TurnsRemaining()) <= travel+float64(cfg.SafetyMargin))
		hard := w.BallDangerHard[m.Position]
		escape := len(fallback.Mice[len(d.jobs)].Path) > 0
		j.action, j.mode = defend(m, d.w.DashHits[m.Position], hard, escape)
		defending = defending || hard > 0 && m.Equipment.Cap == 0
		if j.mode != "" {
			j.target = m.Position
			defending = true
		} else {
			j.search.build(&p.nav, m, localRadius, false, false)
		}
		d.jobs = append(d.jobs, j)
	}
	if ctx.Err() != nil {
		return fallback
	}
	e, k := w.Expedition, len(d.jobs)
	if !defending && cfg.EnableRecall && k > 0 && k <= 3 && k < cfg.RecallThreshold && len(w.Confirmed) > 0 && e.Rate > 0 &&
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

func defend(m game.Mouse, hits [4]int, hardBallHits int, hasSafeEscape bool) (game.MouseAction, string) {
	if m.ImmunityTurns > 0 {
		hits = [4]int{}
	}
	enemyDmg := incoming(hits, m.Facing, m.Equipment.Armor > 0)
	ballDmg := 0
	if m.Equipment.Cap == 0 {
		ballDmg = 75 * hardBallHits
	}
	standDmg := enemyDmg + ballDmg
	if standDmg >= m.HP {
		for k := 1; k <= min(2, m.Pocket.Cheese); k++ {
			if min(100, m.HP+50*k) > standDmg {
				return game.MouseAction{Heal: k}, "heal"
			}
		}
	}
	if ballDmg > 0 && hasSafeEscape {
		return game.MouseAction{}, ""
	}
	if standDmg >= m.HP && m.Pocket.Coins >= 2 {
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

func (d *dispatch) free(m game.Mouse, p game.Point) bool {
	id := d.ends[p]
	avoidDash := m.Pocket.Coins >= 2 || m.Equipment.Cap == 0 && d.w.BallDangerHard[m.Position] > 0
	return (id == "" || id == m.ID) && !v11.Hazard(d.w, p, m.Equipment.Cap) && (!avoidDash || m.ImmunityTurns > 0 || !d.w.DashDanger[p])
}

func (d *dispatch) claim(j *job, mode string, p game.Point) {
	j.mode, j.target = mode, p
	d.targets[p] = true
	if steps := j.search.steps(p); steps >= 0 && steps <= j.mouse.Speed {
		d.ends[p] = j.mouse.ID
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
			for _, id := range s.order[1:s.count] {
				if int(s.localDist[id]) > m.Speed {
					break
				}
				p := s.point(int(id))
				if d.w.Grid[p].Kind != game.Spawn && d.free(m, p) {
					options[i] = append(options[i], p)
				}
			}
			slices.SortStableFunc(options[i], func(a, b game.Point) int {
				return cmp.Compare(d.nav.distance(d.nav.index(a)), d.nav.distance(d.nav.index(b)))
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
		if j.mode != "" || j.spawn || j.returning {
			continue
		}
		consider := func(p game.Point) {
			if d.targets[p] || d.w.Grid[p].Kind == game.Spawn || !d.free(j.mouse, p) {
				return
			}
			detour, ok := d.detour(j, p)
			if !ok {
				return
			}
			value := d.lootValue(j.mouse, p, detour)
			if value > 0 {
				claims = append(claims, lootClaim{i, j.search.steps(p), p, value / max(1, detour+1)})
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
	if l.Bag {
		eligible := m.Equipment.Boots == 0 && detour <= 14 || m.Equipment.Boots > 0 && detour <= 6 &&
			(m.Equipment.Belt == 0 || m.Equipment.Cap == 0 || m.Equipment.Armor == 0 || m.Pocket.Coins < coins)
		if eligible {
			v += w.Bag
		} else if l.Loose != nil {
			l.Pocket, l.Equipment = l.Loose.Pocket, l.Loose.Equipment
		} else {
			return 0
		}
	}
	if confirmed || detour <= 4 {
		v += w.Coins * float64(min(l.Coins, max(0, coins-m.Pocket.Coins)))
		if l.Belt > 0 && m.Equipment.Belt == 0 {
			v += w.Belt
		}
		if l.Armor > 0 && m.Equipment.Armor == 0 {
			v += w.Armor
		}
		if l.Cap > 0 && m.Equipment.Cap == 0 {
			v += w.Cap
		}
	}
	if confirmed || detour <= 8 && (m.HP <= 75 || m.Pocket.Cheese == 0) {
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
			if n.canStep(i, j) && n.distance(j) == cost-n.entryCost(j) {
				next = j
				break
			}
		}
		if next < 0 {
			return game.Point{}, false
		}
		i, cost = next, n.dist[next]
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
			if n.canStep(n.index(p), n.index(q)) {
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
	if m.Position.Dist(n.center) > m.Speed+game.ExitSize {
		return
	}
	// Evacuation is tested at the endpoint. Inside the zero-distance square
	// prefer the center, then its nearest still-untested neighbours.
	d.bypass.build(n, m, localRadius, true, false)
	best, fewest := math.MaxInt, math.MaxInt
	for _, id := range d.bypass.order[1:d.bypass.count] {
		p := d.bypass.point(int(id))
		if _, tried := d.w.Visits[p]; tried || d.targets[p] || !d.free(m, p) {
			continue
		}
		steps := int(d.bypass.localDist[id])
		dist := p.Dist(n.center)
		if dist < best || dist == best && steps < fewest {
			j.target, best, fewest = p, dist, steps
		}
	}
	if best != math.MaxInt {
		d.claim(j, "search center", j.target)
	}
}

// The current cell is deliberately absent from path. A mouse may escape a
// confirmed sweep, and allies may cross in transit even at a reserved landing.
func (d *dispatch) safePath(j *job, path []game.Point) bool {
	if len(path) == 0 || !d.free(j.mouse, path[len(path)-1]) {
		return false
	}
	for i, p := range path {
		if v11.Hazard(d.w, p, j.mouse.Equipment.Cap) || i+1 < len(path) && d.w.Grid[p].Kind == game.Unknown {
			return false
		}
	}
	return true
}

func (d *dispatch) move(index int) {
	j := &d.jobs[index]
	m := j.mouse
	if j.action.Heal == 0 && j.action.Facing == "" && m.Speed > 0 {
		if j.mode == "" {
			d.destination(j)
		}
		if j.target != m.Position || !d.free(m, m.Position) || j.mode == "search center" {
			j.action.Path = d.gradient(j, index)
			if len(j.action.Path) == 0 && j.action.Facing == "" && !d.free(m, m.Position) {
				j.action.Path = d.escapePath(m, nil)
			}
		}
	}
	if d.ends[j.target] == m.ID {
		delete(d.ends, j.target)
	}
	if j.mode == "" || len(j.action.Path) == 0 && j.action.Facing == "" && j.target != m.Position {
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
