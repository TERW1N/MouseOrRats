package sim

import (
	"math"
	"math/bits"

	"datsescape/internal/game"
)

const (
	ringWolfpack = iota
	hybridRelay
	explorer
	realCamper
)

var realRoles = [...]string{"ring_wolfpack", "hybrid_relay", "explorer", "mid_camper"}

// R2's leaders are a selected sample. This mix is a lobby prior, not a
// claim that 12/17 of all participants play the outside ring.
var realMix = [...]int{ringWolfpack, hybridRelay, explorer, realCamper, explorer, ringWolfpack, hybridRelay, explorer, explorer, explorer}

const (
	realUnknown byte = iota
	realWall
	realTrap
	realSpawn
	realFloor // larger values also count visits to an endpoint
)

// Keep explored terrain in 16x16 pages. Most rivals discover only a small
// fraction of the map. None holds a full planner, Engine or global distance map.
type realRival struct {
	kind, sign, size, pitch int
	center, home            point
	inner, outer            int
	pages                   []*[256]byte
	local                   neighborhood
	last                    []game.MouseAction
	active                  bool
	deep, gate              point
	relay                   map[point]int
	returning               [7]bool
}

func (r *realRival) init(kind, index, size int) {
	r.kind, r.size, r.pitch = kind, size, (size+15)/16
	r.center = point{size / 2, size / 2}
	r.inner, r.outer = realRings(size / 2)
	r.sign = 1
	if (index/len(realMix)+index%len(realMix))%2 != 0 {
		r.sign = -1
	}
	r.pages = make([]*[256]byte, r.pitch*r.pitch)
}

func (r *realRival) at(p point) byte {
	if uint(p[0]) >= uint(r.size) || uint(p[1]) >= uint(r.size) {
		return realWall
	}
	page := r.pages[(p[1]>>4)*r.pitch+(p[0]>>4)]
	if page == nil {
		return realUnknown
	}
	return page[(p[1]&15)*16+(p[0]&15)]
}

func (r *realRival) remember(p point, value byte) {
	j := (p[1]>>4)*r.pitch + (p[0] >> 4)
	if r.pages[j] == nil {
		r.pages[j] = new([256]byte)
	}
	r.pages[j][(p[1]&15)*16+(p[0]&15)] = value
}

func (r *realRival) radius2(p point) int { return sq(p.Sub(r.center)) }
func (r *realRival) onTrack(p point) bool {
	d := r.radius2(p)
	return d >= (r.outer-5)*(r.outer-5) && d <= r.outer*r.outer
}

// Once per expedition, route three scouts back towards the deepest
// position reached in an earlier life. Reconstruct only observed routes.
// The rest keep exploring, even if the previous expedition found a dead end.
func (r *realRival) startRelay() {
	if r.kind != hybridRelay || r.deep == (point{}) || 25*r.radius2(r.deep) > 16*r.center[0]*r.center[0] {
		return
	}
	r.relay = map[point]int{r.deep: 0}
	r.gate = point{}
	queue := []point{r.deep}
	for h := 0; h < len(queue); h++ {
		p := queue[h]
		if r.onTrack(p) {
			if r.gate == (point{}) {
				r.gate = p
			}
			continue
		}
		if r.relay[p] >= 480 {
			continue
		}
		for _, d := range game.Directions {
			q := p.Add(d.Delta())
			if _, seen := r.relay[q]; !seen && r.at(q) >= realFloor {
				r.relay[q] = r.relay[p] + 1
				queue = append(queue, q)
			}
		}
	}
	if r.gate != (point{}) {
		r.returning = [7]bool{true, true, true}
	}
}

func (r *realRival) update(v *realView, moves []game.MoveResult) {
	lo, hi := point{r.size, r.size}, point{}
	alive := 0
	for _, m := range v.mice {
		if m.HP == 0 {
			continue
		}
		alive++
		for j := range 2 {
			lo[j] = min(lo[j], m.Position[j])
			hi[j] = max(hi[j], m.Position[j])
		}
	}
	if alive == 0 {
		r.active = false
		return
	}
	if !r.active {
		// Seven occupied cells identify both extents of a 3x3 start.
		if alive == 7 && hi.Sub(lo) == (point{2, 2}) {
			r.home = lo.Add(point{1, 1})
			for y := range 3 {
				for x := range 3 {
					r.remember(lo.Add(point{x, y}), realSpawn)
				}
			}
		}
		r.returning = [7]bool{}
		r.startRelay()
		r.active = true
	}
	for _, m := range moves {
		if m.Reason != "spawn" && m.Reason != "trap" && m.Reason != "teleport" {
			continue
		}
		for _, a := range r.last {
			if a.ID != m.MouseID {
				continue
			}
			if m.Reason == "spawn" && m.Steps >= 0 && m.Steps < len(a.Path) {
				r.remember(a.Path[m.Steps], realSpawn)
			} else if m.Steps > 0 && m.Steps <= len(a.Path) && !r.onTrack(a.Path[m.Steps-1]) {
				r.remember(a.Path[m.Steps-1], realTrap)
			}
		}
	}
	for slot, m := range v.mice {
		if m.HP == 0 {
			continue
		}
		p := m.Position
		if x := r.at(p); x >= realFloor && x < 255 {
			r.remember(p, x+1)
		}
		if r.kind == hybridRelay && (r.deep == (point{}) || r.radius2(p) < r.radius2(r.deep)) {
			r.deep = p
		}
		if r.returning[slot] {
			d, ok := r.relay[p]
			if ok && d <= 10 || !ok && !r.onTrack(p) && r.radius2(p) < (r.outer-5)*(r.outer-5) {
				r.returning[slot] = false
			}
		}
	}
}

func (r *realRival) search(v *realView, m game.Mouse, limit, rotation int) {
	r.local.searchWhere(m.Position, limit, rotation, func(p, q point) bool {
		x := r.at(q)
		if x < realFloor && !(x == realSpawn && r.at(p) == realSpawn) {
			return false
		}
		if v.tile(q).flags&hazard != 0 {
			return false
		}
		if r.kind == ringWolfpack {
			// Never cut a corner through the trapped belt, even on a dash.
			d := r.radius2(q)
			if d < (r.outer-5)*(r.outer-5) || d > r.outer*r.outer && r.radius2(p) <= r.outer*r.outer {
				return false
			}
		}
		return true
	})
}

// Pursue one visible opponent as a pack. A last turn of immunity is
// useful for positioning. It is never permission to hit that mouse.
func (r *realRival) quarry(v *realView, pack point) *realEnemy {
	var best *realEnemy
	win := math.MinInt
	for i := range v.enemy {
		x := &v.enemy[i]
		if x.ImmunityTurns > 2 || !r.onTrack(x.Position) || x.Position.Dist(pack) > 20 {
			continue
		}
		score := 20*bits.OnesCount8(x.seenBy) - x.HP - 3*x.Position.Dist(pack) - 50*x.ImmunityTurns
		if x.DashCooldown != 0 {
			score += 50
		}
		if score > win {
			best, win = x, score
		}
	}
	return best
}

func (r *realRival) strike(v *realView, slot int, m game.Mouse, focus *realEnemy) (game.MouseAction, bool) {
	n := &r.local
	best, which, score := -1, -1, math.MinInt
	for j := range v.enemy {
		target := &v.enemy[j]
		if target.seenBy&(1<<slot) == 0 || target.ImmunityTurns > 0 || target.damage >= target.HP {
			continue
		}
		end := target.Position.Sub(m.Facing.Delta())
		k := n.slot(end)
		if k < 0 || n.seen[k] != n.gen || (end != m.Position && v.tile(end).flags&reserved != 0) {
			continue
		}
		hit := dashDamage(m.Facing, target.Facing)
		if target.Equipment.Armor > 0 && target.hits == 0 {
			hit = 0
		}
		// Prefer a finish, then focus the pack. No cargo requirement:
		// even an unladen scout from another rival team is fair game.
		value := 2*hit + target.damage - target.HP + 8*target.Pocket.Coins - n.dist[k]
		if target == focus {
			value += 65
		}
		if hit+target.damage >= target.HP {
			value += 200
		}
		if target.hits != 0 {
			value += 65
		}
		if value > score {
			best, which, score = k, j, value
		}
	}
	if best < 0 {
		return game.MouseAction{}, false
	}
	target := &v.enemy[which]
	if target.hits > 0 || target.Equipment.Armor == 0 {
		target.damage += dashDamage(m.Facing, target.Facing)
	}
	target.hits++
	v.reserve(n.pos(best))
	path := append(n.path(best), target.Position)
	return game.MouseAction{ID: m.ID, Target: target.ID, Path: path, Boost: n.dist[best] > m.Speed+3}, true
}

func (r *realRival) walk(v *realView, m game.Mouse, slot int, pack point, focus *realEnemy) game.MouseAction {
	n := &r.local
	from := m.Position.Sub(r.center)
	camp := r.kind == realCamper
	if r.onTrack(m.Position) && (camp || r.kind == explorer) && (v.turn+slot)%3 == 0 {
		// Look for an inward gate while crossing the ring. Do not stop
		// to survey if a reachable entrance has already been found.
		inward := direction(point{}.Sub(radialStep(from)))
		if m.Facing != inward && !r.hasGate() {
			return game.MouseAction{ID: m.ID, Facing: inward}
		}
	}
	if camp && absHard(int(math.Sqrt(float64(sq(from))))-r.inner+2) <= 3 && v.tile(m.Position).flags&hazard == 0 && v.turn%6 != 0 {
		// Watch the entrances, periodically shifting post along the track.
		return game.MouseAction{ID: m.ID, Facing: direction(radialStep(from))}
	}
	// Different last steps allow distinct landing cells on a shared
	// target. Keep scouts facing along the track and flankers across it.
	var look point
	if r.kind == ringWolfpack {
		out := radialStep(from)
		look = point{-out[1] * r.sign, out[0] * r.sign}
		if focus != nil && focus.damage < focus.HP {
			look = focus.Facing.Delta()
		} else {
			focus = nil
		}
		switch slot % 3 {
		case 1:
			look = point{look[1], -look[0]}
		case 2:
			look = point{-look[1], look[0]}
		}
		if focus != nil && m.DashCooldown <= 1 && m.Position.Dist(focus.Position) <= m.Speed+3 && r.onTrack(m.Position) {
			end := focus.Position.Sub(look)
			if face := direction(look); face != m.Facing && r.onTrack(end) && r.at(end) >= realFloor &&
				(v.tile(end).flags&reserved == 0 || end == m.Position) {
				return game.MouseAction{ID: m.ID, Facing: face}
			}
		}
	}
	best, score, parent := -1, math.MinInt, -1
	for _, k := range n.queue[1:n.n] {
		if n.dist[k] > m.Speed {
			break
		}
		p := n.pos(k)
		flags := v.tile(p).flags
		if flags&reserved != 0 {
			continue
		}
		to := p.Sub(r.center)
		dist := int(math.Sqrt(float64(sq(to))))
		tangent := (from[0]*to[1] - from[1]*to[0]) * r.sign / max(1, dist)
		value := n.dist[k] * 2
		prev := n.parent[k]
		if r.kind == ringWolfpack {
			value += tangent*10 - absHard(dist-r.outer+2)*5
			if r.onTrack(p) {
				value += 200
			}
			value -= max(0, p.Dist(pack)-8) * 16
			if j := n.slot(p.Sub(look)); j >= 0 && n.seen[j] == n.gen && n.dist[j]+1 == n.dist[k] && r.onTrack(p) && r.onTrack(n.pos(j)) {
				prev = j
				value += 27
			}
			if focus != nil && r.onTrack(m.Position) {
				d := focus.Position.Sub(p)
				facing := p.Sub(n.pos(prev))
				value -= 16 * absHard(p.Dist(focus.Position)-3)
				if facing[0]*d[0]+facing[1]*d[1] >= 0 {
					value += 30
				}
			}
		} else {
			goal := 0
			if camp {
				goal = r.inner - 2
			}
			visits := max(0, int(r.at(p))-int(realFloor))
			value += -absHard(dist-goal)*9 - 35*min(8, visits)
			if r.onTrack(p) {
				value += tangent * 4
			}
			if r.returning[slot] {
				if d, ok := r.relay[p]; ok {
					value = 10000 - 12*d
				} else if r.onTrack(p) {
					g := r.gate.Sub(r.center)
					if (from[0]*g[1]-from[1]*g[0])*r.sign < 0 {
						tangent = -tangent
					}
					value = 1000 + 12*tangent - p.Dist(r.gate)
				}
			}
			if flags&coinHere != 0 && m.Pocket.Coins < 5+2*m.Equipment.Belt {
				value += 110
			}
			if max(absHard(to[0]), absHard(to[1])) <= game.ExitSize/2 && !camp {
				value += 300
			}
		}
		if r.at(p) == realSpawn {
			value -= 1000
		}
		if flags&cheeseHere != 0 && m.Pocket.Cheese == 0 {
			value += 45
		}
		if flags&bagHere != 0 {
			value += 50
		}
		if value > score {
			best, score, parent = k, value, prev
		}
	}
	if best < 0 {
		face := direction(point{}.Sub(m.Facing.Delta()))
		if r.at(m.Position) == realSpawn {
			face = direction(point{}.Sub(radialStep(r.home.Sub(r.center))))
		}
		return game.MouseAction{ID: m.ID, Facing: face}
	}
	v.reserve(n.pos(best))
	n.parent[best] = parent
	return game.MouseAction{ID: m.ID, Path: n.path(best)}
}

func (r *realRival) hasGate() bool {
	for _, i := range r.local.queue[1:r.local.n] {
		if r.radius2(r.local.pos(i)) < (r.outer-5)*(r.outer-5) {
			return true
		}
	}
	return false
}

func (r *realRival) decide(v *realView) game.Command {
	cmd := game.Command{RoundID: v.round, TurnNo: v.turn, Mice: make([]game.MouseAction, 0, 7)}
	var pack point
	count := 0
	for _, m := range v.mice {
		if m.HP > 0 {
			pack = pack.Add(m.Position)
			count++
		}
	}
	if count > 0 {
		pack = point{pack[0] / count, pack[1] / count}
	}
	var focus *realEnemy
	if r.kind == ringWolfpack {
		focus = r.quarry(v, pack)
	}
	for slot, m := range v.mice {
		if m.HP == 0 {
			continue
		}
		attack := m.DashCooldown == 0 && len(v.enemy) > 0 && r.at(m.Position) != realSpawn &&
			(r.kind == ringWolfpack || r.kind == hybridRelay && m.Pocket.Coins < 2 ||
				r.kind == realCamper && r.radius2(m.Position) <= (r.inner+24)*(r.inner+24))
		limit := m.Speed
		if attack {
			limit += 3
			if m.Pocket.Cheese > 0 {
				limit += 3
			}
		}
		r.search(v, m, limit, (slot+v.turn)%4)
		if attack {
			if a, ok := r.strike(v, slot, m, focus); ok {
				cmd.Mice = append(cmd.Mice, a)
				continue
			}
		}
		if m.HP <= 50 && m.Pocket.Cheese > 0 && v.tile(m.Position).flags&hazard == 0 {
			cmd.Mice = append(cmd.Mice, game.MouseAction{ID: m.ID, Heal: 1})
		} else {
			cmd.Mice = append(cmd.Mice, r.walk(v, m, slot, pack, focus))
		}
	}
	r.last = cmd.Mice
	return cmd
}
