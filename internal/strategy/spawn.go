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
	if order := cmp.Compare(d.nav.distance(d.nav.index(a)), d.nav.distance(d.nav.index(b))); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Dist(d.nav.center), b.Dist(d.nav.center)); order != 0 {
		return order
	}
	if start, ok := d.w.MouseSpawnStart[j.mouse.ID]; ok {
		return cmp.Compare(b.Dist(start), a.Dist(start))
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
