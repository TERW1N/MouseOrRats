package strategy

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

// This classifier is independent of the 12-cell pinch detector. The 17th
// cell, map edge or local search boundary makes closure unproven.
func (n *FlatNav) smallFog(start int, origin game.Point) bool {
	if start < 0 || n.cellKind[start] != game.Unknown || n.cost[start] == 0 {
		return false
	}
	var queue [16]int
	queue[0] = start
	count := 1
	for k := 0; k < count; k++ {
		i := queue[k]
		if n.point(i).Dist(origin) >= localRadius {
			return false
		}
		for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
			j := i + off
			if n.cellKind[j] != game.Unknown || slices.Contains(queue[:count], j) {
				continue
			}
			if n.cost[j] == 0 || count == len(queue) {
				return false
			}
			queue[count] = j
			count++
		}
	}
	return true
}

func (n *FlatNav) pocketFrontier(i int, origin game.Point) bool {
	if i < 0 || n.cellKind[i] != game.Floor {
		return false
	}
	found := false
	for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
		j := i + off
		if n.cellKind[j] != game.Unknown {
			continue
		}
		if !n.smallFog(j, origin) {
			return false
		}
		found = true
	}
	return found
}

// Leave any promising contact to Hybrid, including a target on the inner
// side of the rim and a currently immune opponent about to become vulnerable.
func (d *dispatch) rimContact(m game.Mouse) bool {
	if d.quarry(m) != nil {
		return true
	}
	for _, e := range d.w.Enemy {
		if d.w.CanTarget(m, e) && m.Position.Dist(e.Position) <= m.DashReach(m.Pocket.Cheese > 0)+1 {
			return true
		}
	}
	return false
}

func (d *dispatch) assignRimExit() {
	n := d.nav
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if j.mode != "" || j.spawn || m.Speed <= 0 || m.ImmunityTurns < 3 || radial(m.Position, n.center) <= n.pinchRadius-45 || d.rimContact(m) {
			continue
		}
		j.fastRim = true
		// Prefer inward progress along the actual local tree, including paths
		// that start with a lateral step through a doorway. Allow a final probe.
		s := d.bypass
		s.build(n, m, localRadius, true, m.Equipment.Cap == 0, d.trailPenalty(m))
		best := math.Inf(-1)
		var target game.Point
		radius := radial(m.Position, n.center)
		var first [localSize]int32
		for _, slot := range s.order[1:s.count] {
			first[slot] = slot
			if int(s.localDist[slot]) > m.Speed {
				first[slot] = first[s.localParent[slot]]
			}
			q := s.point(int(slot))
			gain := radius - radial(q, n.center)
			if gain <= 0 {
				continue
			}
			end := s.point(int(first[slot]))
			if d.targets[end] || !d.free(m, end) {
				continue
			}
			value := gain + .4*(radius-radial(end, n.center)) - .16*float64(s.localDist[slot])
			if value > best || value == best && end.Less(target) {
				best, target = value, end
			}
		}
		if !math.IsInf(best, -1) && d.safePath(j, s.path(target, m.Speed)) {
			d.claim(j, "rim exit", target)
		}
	}
}
