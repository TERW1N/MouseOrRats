package strategy

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/world"
)

type Planner struct {
	relay      relayPlan
	solo       soloSurvey
	combatMode string
	routes     map[string]*routeState
	round      string
	trip       int
	nav        FlatNav
	local      []localSearch
	bypass     localSearch
	macro      [2]macroSearch
	bank       bankNavigation
}

type job struct {
	fastRim          bool
	relay            bool
	route            *routeState
	mouse            game.Mouse
	search           *localSearch
	spawn, returning bool
	longRoom         bool
	claimed          bool
	macroScout       bool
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
	sharedSoft map[game.Point]bool
	result     game.TickDecision
}

func phaseConfig(w *game.World, cfg game.Config) game.Config {
	if cfg == (game.Config{}) {
		cfg = game.DefaultConfig()
	}
	if cfg.EnableMacroNav && len(w.Confirmed) == 0 && cfg.SurveyWeights != nil {
		cfg.Weights = *cfg.SurveyWeights
	} else if cfg.EnableBankNow && len(w.Confirmed) > 0 && cfg.BankWeights != nil {
		cfg.Weights = *cfg.BankWeights
	}
	return cfg
}

// Reserve in ID order while preserving the wire order of the public command.
func miceByID(mice []game.Mouse) []game.Mouse {
	compare := func(a, b game.Mouse) int { return cmp.Compare(a.ID, b.ID) }
	if slices.IsSortedFunc(mice, compare) {
		return mice
	}
	ordered := slices.Clone(mice)
	slices.SortFunc(ordered, compare)
	return ordered
}

func arenaOrder(d game.TickDecision, mice []game.Mouse) game.TickDecision {
	next := 0
	for _, m := range mice {
		if m.HP <= 0 || next >= len(d.Mice) {
			continue
		}
		for i := next; i < len(d.Mice); i++ {
			if d.Mice[i].ID == m.ID {
				d.Mice[next], d.Mice[i] = d.Mice[i], d.Mice[next]
				next++
				break
			}
		}
	}
	return d
}

// Only an exhausted global wave can prove that every survivor is cut off.
// Reuse the uninterrupted route history instead of flooding the pocket again.
func (d *dispatch) isolatedBySweep() bool {
	w, n, cmd := d.w, d.nav, d.w.LastAccepted
	if len(n.shortSweeps) == 0 || !n.exhausted || w.RoundEndAt.IsZero() || w.TurnDuration <= 0 || w.TurnsRemaining() < 145 ||
		cmd.RoundID != w.RoundID || cmd.TurnNo != w.TurnNo-1 || cmd.Recall {
		return false
	}
	for i := range d.jobs {
		j := &d.jobs[i]
		r, pos := j.route, n.index(j.mouse.Position)
		if j.spawn || !n.passable(pos) || n.cellKind[pos] != game.Floor || n.distance(pos) != unreachable ||
			w.TurnNo-r.progressTurn < soloWindow || !slices.ContainsFunc(cmd.Mice, func(a game.MouseAction) bool { return a.ID == j.mouse.ID }) {
			return false
		}
		for age := range r.recentEnds {
			turn := w.TurnNo - age
			v := r.recentEnds[turn%len(r.recentEnds)]
			if !v.observed || v.turn != turn || v.discoveries != r.discoveries {
				return false
			}
		}
	}
	return true
}

func (p *Planner) Decide(ctx context.Context, w *game.World, cfg game.Config) game.TickDecision {
	started := time.Now()
	cfg = phaseConfig(w, cfg)
	if cfg.CombatMode == "" {
		cfg.CombatMode = game.CombatOff
	}
	// A fresh squad respawns at the same doorway with the earlier survey
	// intact. After a fruitless expedition, let the local field lead one
	// expedition through that accumulated floor before trying macro again.
	if len(w.Mice) > 1 && len(w.Confirmed) == 0 && w.Expedition.Score == 0 && w.Expedition.Completed%2 == 1 {
		cfg.EnableMacroNav = false
	}
	d := dispatch{w: w, cfg: cfg, nav: &p.nav, bypass: &p.bypass, ends: make(map[game.Point]string), targets: make(map[game.Point]bool),
		result: game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{}}, Goals: make(map[string]game.Goal)}}
	if p.combatMode != "" && p.combatMode != cfg.CombatMode {
		// A hunter's patrol history must never guide a courier after reload.
		for _, r := range p.routes {
			r.patrol = patrolState{direction: r.patrol.direction}
			r.macroPath = nil
			r.endEscape()
		}
		p.macro = [2]macroSearch{}
	}
	p.combatMode = cfg.CombatMode
	if !cfg.EnableStuckSoloRecall || w.RoundID != p.round || w.Expedition.Number != p.trip || len(w.Mice) == 0 || len(w.Confirmed) > 0 {
		p.solo = soloSurvey{}
	}
	if cfg.EnableRelay || p.relay.candidates != nil {
		p.prepareRelay(w, cfg)
	}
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
	mice := miceByID(w.Mice)
	fallback := d.fallbackFor(mice)
	if ctx.Err() != nil {
		return arenaOrder(fallback, w.Mice)
	}
	if cfg.EnableStuckSoloRecall && len(w.Confirmed) == 0 {
		center, _ := navigationArea(w, cfg)
		p.solo.observe(w, &p.nav, center)
	}
	p.nav.sync(w, cfg)
	hunter := cfg.CombatMode == game.CombatRingHunter
	if !hunter || slices.ContainsFunc(mice, func(m game.Mouse) bool {
		return w.MouseSpawn[m.ID] == game.SpawnInside || w.Grid[m.Position].Kind == game.Spawn
	}) {
		p.nav.wave(ctx, w)
	}
	if ctx.Err() != nil {
		return arenaOrder(fallback, w.Mice)
	}
	d.fieldReady = true
	if len(p.local) < len(w.Mice) {
		p.local = make([]localSearch, len(w.Mice))
	}
	longest, cargo := 0, 0
	defending := false
	for i, m := range mice {
		if m.HP <= 0 {
			continue
		}
		if p.routes[m.ID].patrol.direction == 0 {
			dir := 1
			if len(d.jobs) >= 4 {
				dir = -1
			}
			p.routes[m.ID].patrol.direction = dir
		}
		cargo += m.Pocket.Coins
		state := w.MouseSpawn[m.ID]
		j := job{route: p.routes[m.ID], mouse: m, search: &p.local[i], spawn: m.ImmunityTurns == 0 &&
			(state == game.SpawnInside || state == game.SpawnUnknown && w.Grid[m.Position].Kind == game.Spawn)}
		if hunter {
			d.prepareHunter(&j, len(fallback.Mice[len(d.jobs)].Path) > 0)
			d.jobs = append(d.jobs, j)
			continue
		}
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
		standHits := 0
		if m.ImmunityTurns == 0 {
			standHits = incoming(d.w.DashHits[m.Position], m.Facing, m.Equipment.Armor > 0)
		}
		escape := len(fallback.Mice[len(d.jobs)].Path) > 0
		j.action, j.mode = d.defense(m, escape)
		defending = defending || game.BallDamage(hard, m.Equipment.Cap) > 0 || standHits > 0 || w.UnsafeStop(m.Position) || w.CautionDanger(m, m.Position)
		if cfg.EnableBankNow && len(w.Confirmed) > 0 && m.Pocket.Coins > 0 {
			threatened := d.w.DashDanger[m.Position] || d.w.DashNextSoft[m.Position] || hard > 0 || w.BallDangerSoft[m.Position]
			wounded := m.HP <= 50 && m.Equipment.Cap == 0
			if wounded && cost < unreachable && travel <= 15 && (m.Pocket.Coins >= 2 || len(w.Mice) <= 2 || travel <= 6 && threatened) {
				j.returning = true
			}
			if wounded || threatened || w.TurnsRemaining() <= int(math.Ceil(travel))+cfg.SafetyMargin || len(w.Mice) <= 2 && w.Expedition.Evacuated > 0 {
				for _, q := range w.Confirmed {
					if q.Dist(m.Position) > m.Speed {
						continue
					}
					if j.mode == "heal" && standHits+game.BallDamage(hard, m.Equipment.Cap) < m.HP || j.mode == "" {
						j.search.build(&p.nav, m, localRadius, j.spawn, false, d.trailPenalty(m))
						if steps := j.search.steps(q); steps > 0 && steps <= m.Speed && d.free(m, q) && d.safePath(&j, j.search.path(q, m.Speed)) {
							j.returning = true
							j.mode = ""
							j.action = game.MouseAction{}
							break
						}
					}
				}
			}
		}
		if j.mode != "" {
			j.target = m.Position
			defending = true
		} else {
			j.search.build(&p.nav, m, localRadius, j.spawn, false, d.trailPenalty(m))
		}
		d.jobs = append(d.jobs, j)
	}
	if ctx.Err() != nil {
		return arenaOrder(fallback, w.Mice)
	}
	e, k := w.Expedition, len(d.jobs)
	d.matchNearby(true)
	if hunter {
		d.hunt()
		if ctx.Err() != nil {
			return arenaOrder(fallback, w.Mice)
		}
		return arenaOrder(d.result, w.Mice)
	}
	d.matchNearby(false)
	if cfg.EnableRelay && len(w.Confirmed) == 0 {
		d.assignRelay(&p.relay)
	}
	if cfg.EnableFastRimExit {
		d.assignRimExit()
	}
	if cfg.EnableMacroNav && len(w.Confirmed) == 0 {
		d.allocateLoot(true)
		d.assignMacro(&p.macro, started, ctx)
	} else {
		for _, j := range d.jobs {
			j.route.macroPath = nil
			j.route.macroGoal, j.route.macroFirst = game.Point{}, ""
			j.route.wasScout = false
		}
		for i := range p.macro {
			p.macro[i].owner = nil
		}
	}
	oldRecall := len(w.Confirmed) > 0 && e.Rate > 0 && e.Completed > 0 && !w.RoundEndAt.IsZero() && w.TurnsRemaining() >= 5+int(math.Ceil(e.AverageTurns)) &&
		e.Rate*float64(longest) > float64(15*cargo+k)+0.005*float64(e.Score*k)
	trip1 := cfg.EnableTrip1PostExitRecall && len(w.Confirmed) > 0 && e.Completed == 0 && cargo == 0 && longest > 15 && w.TurnsRemaining() >= 145 && !w.RoundEndAt.IsZero()
	solo := cfg.EnablePreExitSoloRecall && len(w.Confirmed) == 0 && k == 1 && d.soloRecall(&d.jobs[0])
	stuck := cfg.EnableStuckSoloRecall && p.solo.stalled && k == 1 && d.stuckSoloRecall(&d.jobs[0])
	if !defending && cfg.EnableRecall && k > 0 && k <= 2 && k < cfg.RecallThreshold && (oldRecall || trip1 || solo || stuck || cfg.EnablePelotonFix && d.isolatedBySweep()) {
		d.result.Recall = true
		for _, j := range d.jobs {
			d.result.Goals[j.mouse.ID] = game.Goal{Mode: "recall", Target: j.mouse.Position}
		}
		return d.result
	}
	if cfg.EnableBankNow && len(w.Confirmed) > 0 {
		// While the squad is still establishing a delivery route, put
		// survival supplies and the cleared convoy ahead of ordinary loot.
		if e.Completed == 0 || e.Rate < 0.6 {
			d.allocateLoot(true)
			d.followClearedSteps()
		}
		d.recoverBankRoute(&p.bank)
	}
	d.result.Mice = make([]game.MouseAction, len(d.jobs))
	// Reserve the scouts' actual landings before assigning the convoy. Their
	// former cells are safe one-turn-behind destinations once they vacate.
	for i := range d.jobs {
		if cfg.EnableDualScout && d.jobs[i].macroScout {
			d.move(i)
		}
	}
	d.allocateLoot(false)
	if cfg.EnablePelotonFix && len(w.Confirmed) == 0 {
		d.assignPeloton()
	}
	if cfg.EnableDualScout && d.hasMacroLeader() {
		d.followClearedSteps()
	}
	d.escortCouriers()
	d.assignBranches()
	for i := range d.jobs {
		if ctx.Err() != nil {
			return arenaOrder(fallback, w.Mice)
		}
		if d.result.Mice[i].ID == "" {
			d.move(i)
		}
	}
	if ctx.Err() != nil {
		return arenaOrder(fallback, w.Mice)
	}
	if cfg.CombatMode == game.CombatHybrid && len(w.Enemy) > 0 {
		d.focusFire()
	}
	return arenaOrder(d.result, w.Mice)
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

func (d *dispatch) bankLanding(m game.Mouse, p game.Point) bool {
	return d.w.BankLanding(m, p)
}

func (d *dispatch) softDash(m game.Mouse, p game.Point) bool {
	return m.ImmunityTurns <= 1 && d.w.DashNextSoft[p] && !d.bankLanding(m, p)
}

func (d *dispatch) dashDamage(m game.Mouse, p game.Point, facing game.Dir) int {
	if m.ImmunityTurns > 1 || len(d.w.DashHits) == 0 || d.bankLanding(m, p) {
		return 0
	}
	return incoming(d.w.DashHits[p], facing, m.Equipment.Armor > 0)
}

// A coarse danger flag alone cannot certify a landing. With hit directions
// the scorer can compare the approaches that actually reach it.
func (d *dispatch) noSafeFacing(m game.Mouse, p game.Point) bool {
	if m.ImmunityTurns > 1 || !d.w.DashDanger[p] || d.bankLanding(m, p) {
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
	mustLeave := w.UnsafeStop(p) || w.CautionDanger(m, p) || w.BallParking[p] > 0 && m.Equipment.Cap == 0 && escape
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
	if id != "" && id != m.ID || d.w.CautionDanger(m, p) || d.sharedRisk(m, p) || d.w.UnsafeStop(p) || game.BallDamage(d.w.BallDangerHard[p], m.Equipment.Cap) > 0 {
		return false
	}
	// A caller with just the coarse danger mask has no direction to score.
	return !avoidDash || m.ImmunityTurns > 1 || !d.w.DashDanger[p] || d.bankLanding(m, p) || d.w.DashHits[p] != ([4]int{})
}

// Keep exposed courier destinations out of long-range assignments. A local
// prefix may still break through a survivable hit when the bypass is long.
func (d *dispatch) free(m game.Mouse, p game.Point) bool {
	if !d.canLand(m, p) {
		return false
	}
	if d.softDash(m, p) {
		return false // Ordinary assignments use the soft-exposed route only through prefix fallback.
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
	distantMouth := false
	for i := range d.jobs {
		j := &d.jobs[i]
		if j.mode != "" || j.spawn != spawn || !spawn && !j.returning {
			continue
		}
		m, s := j.mouse, j.search
		if spawn {
			for id, start := range d.w.MouseSpawnStart {
				if d.w.MouseSpawnGroup[id] == d.w.MouseSpawnGroup[m.ID] && start.Dist(d.w.MouseSpawnStart[m.ID]) > m.Speed {
					j.longRoom = true
					break
				}
			}
			// With a proven exit in the local tree, advance to that exit
			// even when a rear mouse needs two turns to cross the room.
			rankLimit := outwardFog
			for _, slot := range s.order[1:s.count] {
				if s.crossed[slot] && d.w.Grid[s.point(int(slot))].Kind != game.Unknown {
					rankLimit = confirmedOutside
					distantMouth = distantMouth || j.longRoom && int(s.localDist[slot]) > m.Speed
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
	// Clear the front of a long room first. Rear mice can then use the
	// scarce forward landings instead of reserving cells back in the room.
	if !spawn || distantMouth {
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

func (d *dispatch) allocateLoot(criticalOnly bool) {
	trackApproach := d.cfg.EnableMacroNav && len(d.w.Confirmed) == 0 || d.cfg.EnableBankNow && len(d.w.Confirmed) > 0
	var claims []lootClaim
	for i := range d.jobs {
		j := &d.jobs[i]
		stocked := j.returning && (j.mouse.Pocket.Cheese >= 2 || j.mouse.Equipment.Cap > 0)
		capacity := 5 + 2*min(1, j.mouse.Equipment.Belt)
		if j.mode != "" || j.fastRim || j.spawn || !criticalOnly && j.macroScout || stocked && (!d.cfg.EnableBankNow || j.mouse.Pocket.Coins >= capacity) {
			continue
		}
		r := j.route
		if r != nil && r.pursuitTurn == d.w.TurnNo-1 && r.pursuitSteps > 0 && (!criticalOnly || r.pursuitCritical) &&
			trackApproach {
			q := r.pursuit
			detour, _ := d.detour(j, q)
			if steps := j.search.steps(q); steps > 0 && steps < r.pursuitSteps && r.lootAttempts[q].deferUntil <= d.w.TurnNo && !d.targets[q] && d.free(j.mouse, q) && !d.noSafeFacing(j.mouse, q) && !d.riskyBag(j.mouse, q, detour > 1) && d.lootValue(j.mouse, q, 0) > 0 {
				r.pursuitTurn, r.pursuitSteps = d.w.TurnNo, steps
				d.claim(j, "loot", q)
				continue
			}
		}
		consider := func(p game.Point) {
			if j.route != nil && j.route.lootAttempts[p].deferUntil > d.w.TurnNo || d.targets[p] || d.w.Grid[p].Kind == game.Spawn || !d.free(j.mouse, p) {
				return
			}
			detour, ok := d.detour(j, p)
			if !ok || p == j.mouse.Position || d.w.BallDangerHard[p] != 0 || d.noSafeFacing(j.mouse, p) || d.riskyBag(j.mouse, p, detour > 1) {
				return
			}
			loot := d.w.Loot[p]
			steps := j.search.steps(p)
			surveying := len(d.w.Confirmed) == 0 && d.cfg.EnableMacroNav
			needsReserve := j.mouse.Equipment.Cap == 0 && j.mouse.Pocket.Cheese == 0
			nearbyGear := loot.Cap > 0 && j.mouse.Equipment.Cap == 0 || loot.Boots > 0 && j.mouse.Equipment.Boots == 0 ||
				unknownBag(loot) && (j.mouse.Equipment.Cap == 0 || j.mouse.Equipment.Boots == 0)
			if surveying && (nearbyGear || needsReserve && loot.Cheese > 0) && steps <= 3*j.mouse.Speed {
				detour = min(detour, float64(steps))
			}
			reserve := needsReserve && ((loot.Cheese > 0 || loot.Cap > 0) && detour <= 8 || unknownBag(loot) && detour <= 4)
			reserve = reserve || surveying && (nearbyGear || needsReserve && loot.Cheese > 0) && steps <= 2*j.mouse.Speed
			reserve = reserve || j.mouse.Equipment.Cap == 0 && j.mouse.Pocket.Cheese == 1 && loot.Cheese > 0 && detour <= 2
			// An escort may collect a cache within one move of its verified
			// corridor. A healthy returning mouse can top up on that corridor.
			spare := d.cfg.EnableBankNow && len(d.w.Confirmed) > 0 && (j.mouse.HP > 50 || j.mouse.Equipment.Cap > 0) &&
				j.mouse.Pocket.Coins < capacity && (loot.Coins > 0 || loot.Belt > 0 && j.mouse.Equipment.Belt == 0) && steps <= 2*j.mouse.Speed && detour <= float64(j.mouse.Speed)
			if stocked && !spare {
				return
			}
			if (j.returning || j.route != nil && j.route.skipLootUntil > d.w.TurnNo) && !(spare || reserve || needsSupplies(j.mouse) && survivalLoot(d.w.Loot[p], detour)) {
				return
			}
			value := d.lootValue(j.mouse, p, detour)
			provision := surveying
			if provision && d.w.TurnNo-loot.LastSeenTurn <= d.cfg.LootMaxAge && steps <= 3*j.mouse.Speed && detour <= float64(2*j.mouse.Speed) {
				m := j.mouse
				food := 2 + 2*min(1, m.Equipment.Belt)
				if loot.Cheese > 0 && m.Pocket.Cheese < food {
					value += d.cfg.Weights.Cheese * float64(min(loot.Cheese, food-m.Pocket.Cheese))
				}
				if loot.Bag && unknownBag(loot) && d.w.BagBlocked[m.ID][p] != m.InventorySig() {
					if m.Equipment.Boots == 0 {
						value += d.cfg.Weights.Boots / 2
					}
					if m.Equipment.Belt == 0 {
						value += d.cfg.Weights.Belt / 2
					}
					if m.Equipment.Cap == 0 {
						value += d.cfg.Weights.Cap
					}
				}
			}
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
				if criticalOnly {
					// A healthy scout diverts only for protection it can pick up
					// along this command. Distant caches belong to the collectors.
					lifeSupport := j.mouse.HP <= 50 && j.mouse.Equipment.Cap == 0 && (l.Cheese > 0 || l.Cap > 0 || unknownBag(l))
					onRoute := steps <= j.mouse.Speed && detour <= 1 && (l.Cheese > 0 && j.mouse.Pocket.Cheese == 0 || l.Cap > 0 && j.mouse.Equipment.Cap == 0 || l.Boots > 0 && j.mouse.Equipment.Boots == 0)
					if !lifeSupport && !onRoute && !(needsReserve && steps <= j.mouse.Speed && (loot.Cheese > 0 || nearbyGear)) {
						return
					}
				}
				price := max(1, detour+1) + float64(steps)/10
				if provision {
					price = 1 + max(0, detour)/float64(max(1, j.mouse.Speed)) + float64(steps)/float64(max(1, 2*j.mouse.Speed))
				}
				if !scout(j.mouse) && d.cfg.UnwalkedPenalty > 0 && !provision {
					price += 0.5 * float64(j.search.trailCost[j.search.slot(p)]) / float64(d.trailPenalty(j.mouse))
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
			if trackApproach && j.route != nil {
				r := j.route
				if r.lootAttempts == nil {
					r.lootAttempts = make(map[game.Point]lootAttempt)
				}
				a, seen := r.lootAttempts[c.p]
				if !seen || a.deferUntil != 0 || c.steps < a.best {
					a = lootAttempt{best: c.steps}
				} else if a.turn != d.w.TurnNo {
					a.misses++
				}
				a.turn = d.w.TurnNo
				if a.misses >= 2 {
					a.deferUntil = a.turn + 40
				}
				r.lootAttempts[c.p] = a
				if a.deferUntil > a.turn {
					continue
				}
			}
			if r := j.route; r != nil {
				r.pursuit, r.pursuitTurn, r.pursuitSteps, r.pursuitCritical = c.p, d.w.TurnNo, c.steps, criticalOnly
			}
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
		if m.Pocket.Coins >= coins && m.Equipment.Boots > 0 && m.Equipment.Belt > 0 && m.Equipment.Armor > 0 &&
			(m.Equipment.Cap > 0 || l.Cap == 0 && !unknownBag(l)) && l.Cheese == 0 {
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

func (d *dispatch) riskyBag(m game.Mouse, p game.Point, offRoute bool) bool {
	if !d.cfg.AvoidMaskedBagDetours || !offRoute || m.HP > 50 || m.Equipment.Cap > 0 || m.Pocket.Coins < 2 {
		return false
	}
	l := d.w.Loot[p]
	return l.HiddenBag && !d.w.OwnSafe[p] && (l.Loose == nil || *l.Loose == (game.Inventory{}))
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
	avoidSweep := j.mouse.VulnerableToBall() && len(d.w.BallDangerSoft) > 0 && !d.bankLanding(j.mouse, path[len(path)-1])
	movement := d.w.StepsFor(j.mouse)
	from, crossed := j.mouse.Position, false
	for i, p := range path {
		if avoidSweep && d.w.BallDangerSoft[p] || !movement.CanStep(from, p, crossed) || d.w.StepHazard(p, j.mouse.Equipment.Cap) || d.w.CautionDanger(j.mouse, p) || d.sharedRisk(j.mouse, p) ||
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
		} else if j.mode != "peloton" {
			if j.mode == "" {
				d.destination(j)
			}
			if j.target != m.Position || !d.free(m, m.Position) || j.mode == "search center" || j.mode == "loot" {
				j.action.Path = d.gradient(j, index)
			}
		}
		if len(j.action.Path) == 0 && j.action.Facing == "" && (!d.free(m, m.Position) || d.dashDamage(m, m.Position, m.Facing) > 0 || m.VulnerableToBall() && d.w.BallDangerSoft[m.Position]) {
			j.action.Path = d.escapePath(m, nil)
			if j.spawn && len(j.action.Path) > 0 {
				j.target = j.action.Path[len(j.action.Path)-1]
			}
		}
	}
	pickup := d.cfg.EnableMacroNav && len(d.w.Confirmed) == 0 && !j.macroScout || d.cfg.EnableBankNow && len(d.w.Confirmed) > 0
	if j.macroScout && j.mode == "macro scout" && len(j.action.Path) > 0 {
		j.action.Path = d.finishNarrowFrontier(j, j.action.Path)
	}
	if (pickup || j.fastRim) && j.mode != "peloton" && !j.relay && len(j.action.Path) > 0 && !j.spawn && j.mode != "escape" &&
		!d.bankLanding(m, j.action.Path[len(j.action.Path)-1]) {
		j.action.Path = d.pickupOnPath(j)
	}
	if j.relay && slices.ContainsFunc(j.action.TravelPath(), func(q game.Point) bool { return relayObstacle(d.w, q) }) {
		j.action.Path = nil
	}
	if d.ends[j.target] == m.ID {
		delete(d.ends, j.target)
	}
	if j.mode == "" || len(j.action.Path) == 0 && j.action.Facing == "" && j.target != m.Position {
		d.release(j)
		j.mode, j.target = "wait", m.Position
	}
	if index == 0 {
		d.leader = j.action.TravelPath()
	}
	end := j.action.Landing(m.Position)
	if j.macroScout {
		j.route.macroExpected, j.route.macroIssued = end, d.w.TurnNo
	}
	d.reserveSoft(m.Position, j.action.TravelPath())
	if j.mode == "loot" && d.w.Loot[j.target].Bag {
		j.route.bagTarget = j.target
		j.route.bagTurn = d.w.TurnNo
	}
	delete(d.ends, m.Position)
	d.ends[end] = m.ID
	j.action.ID = m.ID
	if len(d.result.Mice) == len(d.jobs) {
		d.result.Mice[index] = j.action
	} else {
		d.result.Mice = append(d.result.Mice, j.action)
	}
	d.result.Goals[m.ID] = game.Goal{Mode: j.mode, Target: j.target}
}

// Pickup happens at the destination. Look one command ahead for a small
// lateral stop on the selected route, including visible masked equipment bags.
func (d *dispatch) pickupOnPath(j *job) []game.Point {
	m, path := j.mouse, j.action.Path
	end := path[len(path)-1]
	if j.mode == "loot" && end == j.target {
		return path
	}
	best := 0
	result := path
	capacity := 5 + 2*min(1, m.Equipment.Belt)
	food := 2 + 2*min(1, m.Equipment.Belt)
	for _, slot := range j.search.order[1:j.search.count] {
		steps := int(j.search.localDist[slot])
		if steps > m.Speed {
			break
		}
		q := j.search.point(int(slot))
		l, ok := d.w.Loot[q]
		if !ok || l.LastSeenTurn != d.w.TurnNo || j.route.lootAttempts[q].deferUntil > d.w.TurnNo || d.targets[q] && q != j.target || !d.free(m, q) ||
			d.softDash(m, q) || d.w.BallDangerSoft[q] || d.w.CautionAt(q) {
			continue
		}
		if l.Bag && d.w.BagBlocked[m.ID][q] == m.InventorySig() {
			if l.Loose == nil {
				continue
			}
			l.Pocket, l.Equipment, l.Bag = l.Loose.Pocket, l.Loose.Equipment, false
		}
		value := 9 * min(capacity-m.Pocket.Coins, l.Coins)
		if m.Pocket.Cheese < food && l.Cheese > 0 {
			value += 6
			if m.Pocket.Cheese == 0 && m.Equipment.Cap == 0 {
				value += 12
			}
		}
		if m.Equipment.Cap == 0 && l.Cap > 0 {
			value += 22
		}
		if m.Equipment.Boots == 0 && l.Boots > 0 {
			value += 25
		}
		if m.Equipment.Belt == 0 && l.Belt > 0 {
			value += 18
		}
		if l.Bag && unknownBag(l) {
			if m.Equipment.Cap == 0 {
				value += 10
			}
			if m.Equipment.Boots == 0 {
				value += 10
			}
			if m.Equipment.Belt == 0 {
				value += 6
			}
		}
		// Bound the deviation in both steps and remaining topological travel.
		// Even an apparent shortcut can be on the other side of a wall.
		deviation := q.Dist(end)
		topology := max(0, int(d.nav.distance(d.nav.index(q))-d.nav.distance(d.nav.index(end)))/floorCost)
		score := value - 2*deviation - 2*topology
		direct := false
		for _, step := range path {
			if step == q {
				direct = true
				break
			}
		}
		banking := len(d.w.Confirmed) > 0
		// A stocked carrier can fill its last slot within the same forward
		// command. A wounded carrier or a final approach stays on route.
		roomsLeft := banking && j.returning && m.Pocket.Coins < capacity && m.HP > 50 && (l.Coins > 0 || l.Belt > 0 && m.Equipment.Belt == 0) &&
			end.Dist(d.w.Confirmed[0]) > 2*m.Speed && d.w.TurnsRemaining() > 3*m.Speed && topology <= 2
		if banking && radial(q, d.nav.center)+1 >= radial(m.Position, d.nav.center) && !needsSupplies(m) {
			continue
		}
		if j.fastRim && (!direct || combatLoot(m, l) == 0) {
			continue
		}
		if score <= best || !direct && (deviation > 2 || j.returning && !roomsLeft) || d.riskyBag(m, q, !direct) {
			continue
		}
		candidate := j.search.path(q, m.Speed)
		if !d.safePath(j, candidate) || !d.unthreatenedLanding(m, candidate) || d.trappedByNextSweep(m, q, false) {
			continue
		}
		best, result = score, candidate
	}
	return result
}
