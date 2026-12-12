package strategy

import (
	"cmp"

	"datsescape/internal/game"
)

const (
	confirmedOutside = iota
	outsideFloor
	outwardFog
	otherFrontier
	roomCell
)

// Settled non-room floor has a route to the maze without entering a spawn
// tile. The reverse field need never reach the mouse itself.
func (d *dispatch) spawnGoalRank(j *job, p game.Point) int {
	m := j.mouse
	kind := d.w.Grid[p].Kind
	if slot := j.search.slot(p); slot >= 0 && j.search.crossed[slot] && kind != game.Unknown {
		return confirmedOutside
	}
	if kind == game.Floor && d.w.StepsFor(m).RoomGap(p) {
		return roomCell
	}
	if kind != game.Spawn && d.nav.distance(d.nav.index(p)) < unreachable {
		if kind != game.Unknown {
			return outsideFloor
		}
		if p.Dist(d.nav.center) <= m.Position.Dist(d.nav.center) {
			return outwardFog
		}
	}
	if kind == game.Unknown {
		return otherFrontier
	}
	return roomCell
}

func (d *dispatch) compareSpawnGoals(j *job, a, b game.Point) int {
	if order := cmp.Compare(d.spawnGoalRank(j, a), d.spawnGoalRank(j, b)); order != 0 {
		return order
	}
	// When the leading mice have crossed a mouth, reuse the known-safe
	// exterior landings before sending the rear of the queue into new fog.
	if safeA, safeB := d.w.OwnSafe[a], d.w.OwnSafe[b]; j.longRoom && safeA != safeB {
		if safeA {
			return -1
		}
		return 1
	}
	if order := cmp.Compare(d.nav.distance(d.nav.index(a)), d.nav.distance(d.nav.index(b))); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Dist(d.nav.center), b.Dist(d.nav.center)); order != 0 {
		return order
	}
	if start, ok := d.w.MouseSpawnStart[j.mouse.ID]; ok {
		if order := cmp.Compare(b.Dist(start), a.Dist(start)); order != 0 {
			return order
		}
		// A mouse born in a narrow doorway has already reached the mouth.
		// For equally long exits prefer the one advancing furthest inward,
		// independently of the direction order used by the local search.
		g := d.w.Grid
		if start == j.mouse.Position && (g[start.Add(game.Point{1, 0})].Kind == game.Wall && g[start.Sub(game.Point{1, 0})].Kind == game.Wall ||
			g[start.Add(game.Point{0, 1})].Kind == game.Wall && g[start.Sub(game.Point{0, 1})].Kind == game.Wall) {
			da, db := a.Sub(d.nav.center), b.Sub(d.nav.center)
			return cmp.Compare(da[0]*da[0]+da[1]*da[1], db[0]*db[0]+db[1]*db[1])
		}
	}
	return 0
}

func (d *dispatch) leaveSpawn(j *job) []game.Point {
	m, s := j.mouse, j.search
	if j.claimed {
		path := s.path(j.target, m.Speed)
		if d.safePath(j, path) {
			return path
		}
		d.release(j)
	}

	// A single narrow door may have fewer free landings than mice. Aim at
	// the nearest exterior in the full local tree and advance along its path
	// as far as the endpoint reservations and hazards permit.
	var bestPath []game.Point
	var bestGoal game.Point
	bestRank, bestSteps := roomCell+1, localRadius+1
	for _, slot := range s.order[1:s.count] {
		q := s.point(int(slot))
		rank, steps := d.spawnGoalRank(j, q), int(s.localDist[slot])
		if rank > bestRank {
			continue
		}
		if rank == bestRank {
			if rank < roomCell {
				if steps > bestSteps || steps == bestSteps && d.compareSpawnGoals(j, q, bestGoal) >= 0 {
					continue
				}
			} else if q.Dist(d.nav.center) >= bestGoal.Dist(d.nav.center) {
				continue
			}
		}
		path := s.path(q, m.Speed)
		for len(path) > 0 && !d.safePath(j, path) {
			path = path[:len(path)-1]
		}
		if len(path) > 0 {
			bestGoal, bestRank, bestSteps, bestPath = q, rank, steps, path
		}
	}
	j.mode, j.target = "leave spawn", bestGoal
	return bestPath
}
