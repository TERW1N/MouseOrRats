package sim

import (
	"math/rand/v2"
	"slices"

	"datsescape/internal/game"
)

var archetypes = [...]string{"naive_codex", "speed_farmer", "exit_shark"}

const (
	naive = iota
	farmer
	shark
	rimHunter
)

// One bounded BFS shared by the local controllers. Only the static exit
// distance is consulted outside this window. Parent links recover the route.
const localReach = 13 // Legacy rival sight remains localReach + 1.
const maxLocalReach = 16
const localSide = 2*maxLocalReach + 1

type neighborhood struct {
	origin point
	seen   [localSide * localSide]uint32
	gen    uint32
	queue  [localSide * localSide]int
	parent [localSide * localSide]int
	dist   [localSide * localSide]int
	n      int
}

func (n *neighborhood) pos(j int) point {
	return n.origin.Add(point{j%localSide - maxLocalReach, j/localSide - maxLocalReach})
}
func (n *neighborhood) slot(p point) int {
	d := p.Sub(n.origin)
	if max(d[0], -d[0], d[1], -d[1]) > maxLocalReach {
		return -1
	}
	return (d[1]+maxLocalReach)*localSide + d[0] + maxLocalReach
}
func (n *neighborhood) search(a *arena, from point, limit, rotation int, danger *dangerField) {
	n.searchWhere(from, limit, rotation, func(p, q point) bool {
		return a.open(q) && (a.spawn(q) == 0 || a.spawn(p) == a.spawn(q)) && !danger.has(a.index(q))
	})
}

// searchWhere bounds the search to maxLocalReach steps. The caller supplies
// passability: legacy rivals use true terrain, finals use their own memory.
func (n *neighborhood) searchWhere(from point, limit, rotation int, passable func(point, point) bool) {
	limit = min(limit, maxLocalReach)
	n.origin = from
	n.gen++
	if n.gen == 0 {
		clear(n.seen[:])
		n.gen = 1
	}
	start := n.slot(from)
	n.n = 1
	n.queue[0] = start
	n.seen[start] = n.gen
	n.dist[start] = 0
	for h := 0; h < n.n; h++ {
		id := n.queue[h]
		p := n.pos(id)
		if n.dist[id] >= limit {
			break
		}
		for k := range 4 {
			d := game.Directions[(k+rotation)%4].Delta()
			q := p.Add(d)
			j := id + d[0] + localSide*d[1]
			if n.seen[j] == n.gen || !passable(p, q) {
				continue
			}
			n.seen[j] = n.gen
			n.dist[j] = n.dist[id] + 1
			n.parent[j] = id
			n.queue[n.n] = j
			n.n++
		}
	}
}
func (n *neighborhood) path(j int) []point {
	path := make([]point, n.dist[j])
	for i := len(path) - 1; i >= 0; i-- {
		path[i] = n.pos(j)
		j = n.parent[j]
	}
	return path
}

type rival struct {
	kind  int
	rng   *rand.Rand
	local neighborhood
}

// Reuse dense danger masks and clear just the swept cells between turns.
type dangerField struct {
	cells  []bool
	marked []int
}

func (f *dangerField) reset(size int) {
	if f.cells == nil {
		f.cells = make([]bool, size)
	}
	for _, i := range f.marked {
		f.cells[i] = false
	}
	f.marked = f.marked[:0]
}
func (f *dangerField) mark(i int) {
	if !f.cells[i] {
		f.marked = append(f.marked, i)
		f.cells[i] = true
	}
}
func (f *dangerField) has(i int) bool { return f != nil && len(f.cells) > 0 && f.cells[i] }

type flight struct {
	path   [game.BallSpeed + 1]point
	facing game.Dir
}
type ballForecast struct {
	near, full dangerField
	turn       int
	flights    []flight
}

// Wall bounces are independent of mouse actions. Rivals and phase 7 use the
// same six steps, computed once per active ball for the current turn.
func (e *Engine) forecast() *ballForecast {
	f := &e.ballForecast
	if f.turn == e.turn {
		return f
	}
	f.turn = e.turn
	if len(e.board.balls) == 0 {
		return f
	}
	f.near.reset(len(e.board.floor))
	f.full.reset(len(e.board.floor))
	if len(f.flights) != len(e.board.balls) {
		f.flights = make([]flight, len(e.board.balls))
	}
	for j, b := range e.board.balls {
		if e.turn < b.again {
			continue
		}
		v := &f.flights[j]
		v.path, v.facing = e.board.ballPath(b)
		for step, p := range v.path {
			i := e.board.index(p)
			f.full.mark(i)
			if step <= 4 {
				f.near.mark(i)
			}
		}
	}
	return f
}
func (r *rival) hunt(e *Engine, u unit, rotation int) (game.MouseAction, bool) {
	if u.DashCooldown > 0 {
		return game.MouseAction{}, false
	}
	reach := u.Speed + 3
	if u.Pocket.Cheese > 0 {
		reach += 3
	}
	var targets []int
	for j, v := range e.units {
		if v.live && v.team != u.team && (r.kind == rimHunter || v.Pocket.Coins >= 2) && v.Position.Dist(u.Position) <= reach+1 && e.localSight(u.Mouse, v.Position) {
			targets = append(targets, j)
		}
	}
	if len(targets) == 0 {
		return game.MouseAction{}, false
	}
	slices.SortStableFunc(targets, func(i, j int) int {
		if r.kind == rimHunter && e.units[i].HP != e.units[j].HP {
			return e.units[i].HP - e.units[j].HP
		}
		return e.units[j].Pocket.Coins - e.units[i].Pocket.Coins
	})
	r.local.search(e.board, u.Position, reach, rotation, nil)
	for _, j := range targets {
		v := e.units[j]
		slot := r.local.slot(v.Position.Sub(u.Facing.Delta()))
		if slot < 0 || r.local.seen[slot] != r.local.gen {
			continue
		}
		path := append(r.local.path(slot), v.Position)
		return game.MouseAction{ID: u.ID, Path: path, Target: v.ID, Boost: len(path)-1 > u.Speed+3}, true
	}
	// Face a reachable approach for the next turn.
	for _, dir := range game.Directions {
		slot := r.local.slot(e.units[targets[0]].Position.Sub(dir.Delta()))
		if slot >= 0 && r.local.seen[slot] == r.local.gen && dir != u.Facing {
			return game.MouseAction{ID: u.ID, Facing: dir}, true
		}
	}
	return game.MouseAction{}, false
}
func (r *rival) decide(e *Engine, ti int, f *ballForecast) game.Command {
	cmd := game.Command{RoundID: e.roundID, TurnNo: e.turn, Mice: []game.MouseAction{}}
	ends := make(map[point]bool)
	for _, u := range e.roster(ti) {
		if !u.live {
			continue
		}
		if u.HP <= 50 && u.Pocket.Cheese > 0 && r.kind != naive {
			cmd.Mice = append(cmd.Mice, game.MouseAction{ID: u.ID, Heal: 1})
			continue
		}
		rotation := r.rng.IntN(4)
		nearExit := sq(u.Position.Sub(e.board.center)) <= 35*35
		rim := max(0, e.board.radius-100)
		if r.kind == shark && nearExit || r.kind == rimHunter && sq(u.Position.Sub(e.board.center)) >= rim*rim {
			if a, ok := r.hunt(e, u, rotation); ok {
				cmd.Mice = append(cmd.Mice, a)
				continue
			}
		}
		danger := &f.full
		if r.kind == naive {
			danger = &f.near
		}
		r.local.search(e.board, u.Position, u.Speed, rotation, danger)
		var best int
		bestScore := -1 << 30
		for _, j := range r.local.queue[1:r.local.n] {
			p := r.local.pos(j)
			if ends[p] {
				continue
			}
			if _, occupied := e.occ[p]; occupied {
				continue
			}
			if e.board.spawn(p) != 0 && e.board.spawn(u.Position) == 0 {
				continue
			}
			dist := int(e.board.dist[e.board.index(p)])
			if dist < 0 {
				continue
			}
			progress := int(e.board.dist[e.board.index(u.Position)]) - dist
			score := progress*9 + r.local.dist[j] + r.rng.IntN(7)
			loot := e.board.loose[p]
			bagHere := len(e.board.bags[p]) > 0
			switch r.kind {
			case naive:
				fwd := u.Facing.Delta()
				d := p.Sub(u.Position)
				score = r.rng.IntN(30) + r.local.dist[j]*3 + (d[0]*fwd[0]+d[1]*fwd[1])*2
				if loot.Coins > 0 && u.Pocket.Coins < 5 || bagHere {
					score += 60
				}
			case farmer:
				if u.Pocket.Coins < 4 && (loot.Coins > 0 || bagHere) {
					score += 95
				}
				if loot.Cheese > 0 && u.Pocket.Cheese == 0 {
					score += 45
				}
			case rimHunter:
				// Tangentially patrol while keeping a buffer from the
				// inner edge of the belt and the closed outside wall.
				from := u.Position.Sub(e.board.center)
				to := p.Sub(e.board.center)
				d := to.Sub(from)
				tangent := (from[0]*d[1] - from[1]*d[0]) / max(1, e.board.radius)
				if (u.team+e.turn/120)%2 != 0 {
					tangent = -tangent
				}
				preferred := max(rim, e.board.radius-55)
				r2 := sq(to)
				target2 := preferred * preferred
				radialError := max(r2-target2, target2-r2) / max(1, 2*preferred)
				score = tangent*8 - radialError*2 + r.local.dist[j]*2 + r.rng.IntN(12)
				if loot.Cheese > 0 && u.Pocket.Cheese == 0 {
					score += 25
				}
			case shark:
				if nearExit && u.Pocket.Coins < 2 {
					// Patrol the approaches until a courier or dropped bag appears.
					if dist < 6 {
						score -= 70
					}
					if dist < 25 {
						score -= progress * 10
					}
				}
				if bagHere {
					score += 120
				}
				if loot.Coins > 0 && u.Pocket.Coins < 2 {
					score += 60
				}
			}
			if e.board.exit(p) && r.kind != rimHunter && (r.kind != shark || u.Pocket.Coins > 0) {
				score += 150
			}
			if e.board.spawn(u.Position) != 0 && e.board.spawn(p) == 0 {
				score += 200
			}
			if score > bestScore {
				best, bestScore = j, score
			}
		}
		if bestScore != -1<<30 {
			path := r.local.path(best)
			ends[path[len(path)-1]] = true
			cmd.Mice = append(cmd.Mice, game.MouseAction{ID: u.ID, Path: path})
		}
	}
	return cmd
}
