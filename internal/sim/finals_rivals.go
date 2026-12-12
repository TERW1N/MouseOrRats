package sim

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

const (
	midCamper = iota
	edgeHunter
	centerPack
)

var finalsRoles = [...]string{"mid_camper", "edge_hunter", "center_pack"}

// A team keeps only observations. In particular, these controllers have no
// engine reference: the legacy arena.dist, occupied cells behind walls and
// engine-wide forecasts are deliberately not inputs.
type finalsRival struct {
	kind          int
	navigator     *bot // An independent V12 route planner for center-bound squads.
	center        point
	radius        int
	known         map[point]game.CellKind
	visits        map[point]int
	danger, taken map[point]bool
	last          []game.MouseAction
	local         neighborhood
}

func (r *finalsRival) observe(s game.Snapshot) {
	if r.known == nil {
		size := s.MapSize()
		r.radius = min(size[0], size[1]) / 2
		r.center = point{size[0] / 2, size[1] / 2}
		r.known = make(map[point]game.CellKind)
		r.visits = make(map[point]int)
		r.danger = make(map[point]bool)
		r.taken = make(map[point]bool)
	}
	clear(r.danger)
	clear(r.taken)
	for _, p := range s.Walls {
		r.known[p] = game.Wall
	}
	for _, p := range s.Cells {
		if r.known[p] != game.Spawn {
			r.known[p] = game.Floor
		}
	}
	// Only infer forbidden re-entry from this team's own rejected step.
	for _, m := range s.Moves {
		if m.Reason != "spawn" {
			continue
		}
		for _, a := range r.last {
			if a.ID == m.MouseID && m.Steps >= 0 && m.Steps < len(a.Path) {
				r.known[a.Path[m.Steps]] = game.Spawn
			}
		}
	}
	for _, m := range s.Mice {
		r.known[m.Position] = game.Floor
		r.visits[m.Position]++
		r.taken[m.Position] = true
	}
	for _, v := range s.Enemy {
		r.taken[v.Position] = true
	}
	// Stop projecting at fog; never sample the actual ball's next bounce.
	for _, t := range s.Traps {
		if t.Type != "ball" {
			continue
		}
		p, d := t.Position, t.Facing.Delta()
		r.danger[p] = true
		for range game.BallSpeed {
			if r.known[p.Add(d)] == game.Wall {
				d = point{-d[0], -d[1]}
			}
			p = p.Add(d)
			if r.known[p] != game.Floor {
				break
			}
			r.danger[p] = true
		}
	}
}

func (r *finalsRival) search(m game.Mouse, limit int) {
	// Callers use the observed speed. Even boosted legacy rivals reach at
	// most 7+3+3 = 13, while a speed-10 rival can reach 16.
	r.local.searchWhere(m.Position, limit, 0, func(_, q point) bool {
		return r.known[q] == game.Floor && !r.danger[q]
	})
}
func (r *finalsRival) route(to point) ([]point, bool) {
	slot := r.local.slot(to)
	if slot < 0 || r.local.seen[slot] != r.local.gen {
		return nil, false
	}
	return r.local.path(slot), true
}

// The last path entry names the victim, not the attacker's landing.
// Distinct facing directions therefore give distinct stops for a pair.
func (r *finalsRival) strikePath(m game.Mouse, v game.EnemyMouse) (game.MouseAction, bool) {
	stop := v.Position.Sub(m.Facing.Delta())
	if m.DashCooldown != 0 || v.ImmunityTurns > 0 || !slices.Contains(v.SeenBy, m.ID) ||
		(r.taken[stop] && stop != m.Position) || r.danger[stop] {
		return game.MouseAction{}, false
	}
	reach := m.Speed + 3
	if m.Pocket.Cheese > 0 {
		reach += 3
	}
	if m.Position.Dist(stop) > reach {
		return game.MouseAction{}, false
	}
	r.search(m, reach)
	path, ok := r.route(stop)
	if !ok {
		return game.MouseAction{}, false
	}
	return game.MouseAction{ID: m.ID, Target: v.ID, Path: append(path, v.Position), Boost: len(path) > m.Speed+3}, true
}

// Strike before ordinary movement, then pick up at the endpoint. This is a
// contingent play, not a guaranteed kill: turning, a counter-dash, a hidden
// hatch or another squad can still invalidate the predicted drop.
func (r *finalsRival) ambush(s game.Snapshot) []game.MouseAction {
	for _, v := range s.Enemy {
		if v.Pocket.Coins == 0 || v.ImmunityTurns > 0 || sq(v.Position.Sub(r.center)) > 35*35 {
			continue
		}
		type shot struct {
			game.MouseAction
			facing game.Dir
		}
		var hits []shot
		for _, m := range s.Mice {
			if a, ok := r.strikePath(m, v); ok {
				hits = append(hits, shot{a, m.Facing})
			}
		}
		// Hit order follows stable squad slots, including the armor charge.
		for i, a := range hits {
			for _, b := range hits[i+1:] {
				stopA, stopB := v.Position.Sub(a.facing.Delta()), v.Position.Sub(b.facing.Delta())
				if stopA == stopB {
					continue
				}
				damage := dashDamage(b.facing, v.Facing)
				if v.Equipment.Armor == 0 {
					damage += dashDamage(a.facing, v.Facing)
				}
				if damage < min(100, v.HP+50*v.Pocket.Cheese) {
					continue
				}
				for _, m := range s.Mice {
					if m.ID == a.ID || m.ID == b.ID || m.Pocket.Coins >= 5+2*m.Equipment.Belt {
						continue
					}
					r.search(m, m.Speed)
					path, ok := r.route(v.Position)
					if !ok {
						continue
					}
					r.taken[stopA], r.taken[stopB] = true, true
					return []game.MouseAction{a.MouseAction, b.MouseAction, {ID: m.ID, Path: path}}
				}
			}
		}
	}
	return nil
}

// An outward-looking post needs two observed floor cells ahead and observed
// walls on BOTH sides of a one-to-three-wide throat. Fog isn't a wall.
func (r *finalsRival) post(p point) game.Dir {
	d := p.Sub(r.center)
	if 25*sq(d) < 4*r.radius*r.radius || 25*sq(d) > 9*r.radius*r.radius {
		return ""
	}
	out := game.Right
	if d[0] < 0 {
		out = game.Left
	}
	if absHard(d[1]) > absHard(d[0]) {
		out = game.Down
		if d[1] < 0 {
			out = game.Up
		}
	}
	f := out.Delta()
	if r.known[p.Add(f)] != game.Floor || r.known[p.Add(f).Add(f)] != game.Floor {
		return ""
	}
	width := 1
	for _, side := range []point{{f[1], -f[0]}, {-f[1], f[0]}} {
		q := p.Add(side)
		for width <= 3 && r.known[q] == game.Floor {
			width++
			q = q.Add(side)
		}
		if width > 3 || r.known[q] != game.Wall {
			return ""
		}
	}
	return out
}

func (r *finalsRival) hunt(m game.Mouse, s game.Snapshot) (game.MouseAction, bool) {
	if r.kind == centerPack {
		return game.MouseAction{}, false
	}
	post := r.post(m.Position)
	rim := max(0, r.radius-100)
	if r.kind == midCamper && post == "" || r.kind == edgeHunter && sq(m.Position.Sub(r.center)) < rim*rim {
		return game.MouseAction{}, false
	}
	var stage game.Dir
	var scout game.MouseAction
	var scoutStop point
	for _, v := range s.Enemy {
		if a, ok := r.strikePath(m, v); ok {
			stop := v.Position.Sub(m.Facing.Delta())
			if r.kind == edgeHunter || v.Pocket.Coins > 0 {
				r.taken[stop] = true
				return a, true
			}
			// Campers prefer cargo, but an exposed scout is still a target.
			scout, scoutStop = a, stop
		}
		// The last protected turn is a staging turn, not a hit. The
		// hunter may itself still be immune when it attacks next turn.
		if r.kind == edgeHunter && v.ImmunityTurns <= 1 && m.DashCooldown <= 1 && m.Position.Dist(v.Position) <= m.Speed+4 {
			for _, f := range game.Directions {
				q := v.Position.Sub(f.Delta())
				if r.known[q] == game.Floor && (!r.taken[q] || q == m.Position) && sq(q.Sub(m.Position)) < sq(v.Position.Sub(m.Position)) {
					stage = f
					break
				}
			}
		}
	}
	if scout.ID != "" {
		r.taken[scoutStop] = true
		return scout, true
	}
	if r.kind == midCamper {
		stage = post
	}
	if stage == "" || r.danger[m.Position] {
		return game.MouseAction{}, false
	}
	if stage == m.Facing {
		stage = ""
	}
	return game.MouseAction{ID: m.ID, Facing: stage}, true
}

func (r *finalsRival) travel(m game.Mouse, s game.Snapshot) game.MouseAction {
	r.search(m, m.Speed)
	n := &r.local
	target := r.radius / 2
	switch r.kind {
	case edgeHunter:
		target = r.radius - min(55, r.radius/5)
	case centerPack:
		target = 9
		if m.Pocket.Coins > 0 {
			target = 0
		}
	}
	best, win := 0, math.MinInt
	for _, j := range n.queue[1:n.n] {
		p := n.pos(j)
		if r.taken[p] {
			continue
		}
		dist := int(math.Sqrt(float64(sq(p.Sub(r.center)))))
		score := -absHard(dist-target)*9 + 3*n.dist[j] - 25*r.visits[p]
		if r.kind == midCamper && r.post(p) != "" {
			score += 100
		}
		if r.kind == centerPack && m.Pocket.Coins > 0 && slices.Contains(s.EvacuationCells, p) {
			score += 200
		}
		for _, bag := range s.Bags {
			if bag.Position == p {
				score += 30
				break
			}
		}
		if score > win {
			best, win = j, score
		}
	}
	if win == math.MinInt {
		// An outward-looking spawn can present only walls.
		return game.MouseAction{ID: m.ID, Facing: direction(point{}.Sub(m.Facing.Delta()))}
	}
	r.taken[n.pos(best)] = true
	return game.MouseAction{ID: m.ID, Path: n.path(best)}
}

func (r *finalsRival) decide(s game.Snapshot, navigation *game.Command) game.Command {
	r.observe(s)
	cmd := game.Command{RoundID: s.RoundID, TurnNo: s.TurnNo, Mice: []game.MouseAction{}}
	if r.kind == centerPack && len(s.Mice) >= 3 {
		if actions := r.ambush(s); len(actions) > 0 {
			cmd.Mice = actions
		}
	}
	useNavigation := func(m game.Mouse) bool {
		return sq(m.Position.Sub(r.center)) > 35*35 || m.Pocket.Coins > 0
	}
	// Preserve the navigator's legal exchanges of vacated endpoints when
	// no team member needs a tactical override.
	if navigation != nil && len(cmd.Mice) == 0 && !slices.ContainsFunc(s.Mice, func(m game.Mouse) bool { return !useNavigation(m) }) {
		r.last = navigation.Mice
		return *navigation
	}
	for _, m := range s.Mice {
		if slices.ContainsFunc(cmd.Mice, func(a game.MouseAction) bool { return a.ID == m.ID }) {
			continue
		}
		// Keep routing separated members toward the center while their
		// teammates patrol, or deliver after a successful pickup.
		if navigation != nil && useNavigation(m) {
			for _, a := range navigation.Mice {
				if a.ID != m.ID {
					continue
				}
				if len(a.Path) > 0 {
					p := a.Path[len(a.Path)-1]
					if r.taken[p] && p != m.Position {
						// A tactical slot now owns this stop. Choose a local
						// alternative rather than sending a conflicting move.
						cmd.Mice = append(cmd.Mice, r.travel(m, s))
						break
					}
					r.taken[p] = true
				}
				cmd.Mice = append(cmd.Mice, a)
				break
			}
			continue
		}
		a, ok := r.hunt(m, s)
		if !ok {
			if m.HP <= 50 && m.Pocket.Cheese > 0 && !r.danger[m.Position] {
				a = game.MouseAction{ID: m.ID, Heal: 1}
			} else {
				a = r.travel(m, s)
			}
		}
		if len(a.Path) > 0 || a.Facing != "" || a.Heal > 0 {
			cmd.Mice = append(cmd.Mice, a)
		}
	}
	r.last = cmd.Mice
	return cmd
}
