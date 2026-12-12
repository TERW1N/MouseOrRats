package sim

import (
	"slices"

	"datsescape/internal/game"
)

type viewKey struct {
	pos    point
	facing game.Dir
}
type slope struct{ n, d int }

// Scan rows using exact rational slopes to the near corners of the occluders.
// Floor centres must be inside the angular interval; the first blocking tile
// at either edge is itself visible. There is no distance cut-off.
func (e *Engine) cast(origin point, facing game.Dir, occupied bool, out []point) []point {
	return e.castTo(origin, facing, occupied, out, e.board.size)
}

func (e *Engine) castTo(origin point, facing game.Dir, occupied bool, out []point, limit int) []point {
	out = append(out, origin)
	for _, dir := range game.Directions {
		forward, look := dir.Delta(), facing.Delta()
		side := point{-forward[1], forward[0]}
		dot := forward[0]*look[0] + forward[1]*look[1]
		// Archived seenBy includes targets up to 90 degrees to either side.
		if dot < 0 {
			continue
		}
		low, high := slope{-1, 1}, slope{1, 1}
		if dot == 0 {
			if side[0]*look[0]+side[1]*look[1] > 0 {
				low.n = 0
			} else {
				high.n = 0
			}
		}
		var scan func(int, slope, slope)
		scan = func(depth int, lo, hi slope) {
			if depth > limit || lo.n*hi.d > hi.n*lo.d {
				return
			}
			// Round the two endpoints to nearest, with ties rounding inward.
			first := floorDiv(2*depth*lo.n+lo.d, 2*lo.d)
			last := -floorDiv(-2*depth*hi.n+hi.d, 2*hi.d)
			prevWall := false
			for col := first; col <= last; col++ {
				p := point{origin[0] + depth*forward[0] + col*side[0], origin[1] + depth*forward[1] + col*side[1]}
				wall := !e.board.open(p)
				if occupied && !wall {
					_, wall = e.occ[p]
				}
				if e.board.inSquare(p) && (wall || col*lo.d >= depth*lo.n && col*hi.d <= depth*hi.n) {
					out = append(out, p)
				}
				edge := slope{2*col - 1, 2 * depth}
				if col > first {
					if prevWall && !wall {
						lo = edge
					}
					if !prevWall && wall {
						scan(depth+1, lo, edge)
					}
				}
				prevWall = wall
			}
			if first <= last && !prevWall {
				scan(depth+1, lo, hi)
			}
		}
		scan(1, low, high)
	}
	return out
}
func floorDiv(n, d int) int {
	q := n / d
	if n%d < 0 {
		q--
	}
	return q
}

func (e *Engine) field(m game.Mouse, dynamic bool) []point {
	points := e.cast(m.Position, m.Facing, dynamic, nil)
	d := m.Facing.Delta()
	side := point{-d[1], d[0]}
	ahead := m.Position.Add(d)
	_, blocked := e.occ[ahead]
	if !e.board.finals && (!e.board.open(m.Position.Add(side)) || !e.board.open(m.Position.Sub(side))) && e.board.open(ahead) && !(dynamic && blocked) {
		points = e.cast(ahead, m.Facing, dynamic, points)
	}
	slices.SortFunc(points, comparePoint)
	return slices.Compact(points)
}
func (e *Engine) vision(m game.Mouse) []point {
	k := viewKey{m.Position, m.Facing}
	static, ok := e.views[k]
	if !ok {
		static = e.field(m, false)
		// Finals rivals share the full FoV, so caching all 350 mice's views
		// for a round would keep hundreds of thousands of poses alive.
		if e.board.finals && len(e.views) >= 4096 {
			clear(e.views)
		}
		e.views[k] = static
	}
	for _, p := range static {
		if p != m.Position {
			if _, occupied := e.occ[p]; occupied {
				if e.board.hard {
					return e.occludeStatic(m.Position, static)
				}
				return e.field(m, true)
			}
		}
	}
	return static
}

// Occupants can only remove statically visible cells. Trace each candidate's
// centre ray to avoid treating an unrelated mouse as a wall in the angular
// scan, which can expose a tile behind a corner (MR-06).
func (e *Engine) occludeStatic(from point, static []point) []point {
	out := make([]point, 0, len(static))
	for _, to := range static {
		d := to.Sub(from)
		n := max(d[0], -d[0], d[1], -d[1])
		seen := true
		for i := 1; i < n; i++ {
			p := from.Add(point{floorDiv(2*i*d[0]+n, 2*n), floorDiv(2*i*d[1]+n, 2*n)})
			if _, occupied := e.occ[p]; occupied {
				// A mouse behind a static obstruction must not suddenly
				// become an occluder when a different mouse comes into view.
				if _, visible := slices.BinarySearchFunc(static, p, comparePoint); visible {
					seen = false
					break
				}
			}
		}
		if seen {
			out = append(out, to)
		}
	}
	return out
}

const rivalSight = localReach + 1

// Rival perception is local. Trace the centre line, including the blocking
// mouse at the target, without constructing a full shadowcast for a rival.
func (e *Engine) localSight(m game.Mouse, to point) bool {
	d := to.Sub(m.Position)
	f := m.Facing.Delta()
	forward := d[0]*f[0] + d[1]*f[1]
	if forward < 0 || m.Position.Dist(to) > rivalSight {
		return false
	}
	n := max(d[0], -d[0], d[1], -d[1])
	for i := 1; i < n; i++ {
		p := m.Position.Add(point{floorDiv(2*i*d[0]+n, 2*n), floorDiv(2*i*d[1]+n, 2*n)})
		if !e.board.open(p) {
			return false
		}
		if _, ok := e.occ[p]; ok {
			return false
		}
	}
	return true
}
