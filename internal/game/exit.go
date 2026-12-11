package game

const ExitSize = 5

// CenteredExit returns the exact center when the native dimensions and all
// supplied exit observations agree. A single visible corner suffices.
func CenteredExit(size [2]int, cells []Point) (Point, bool) {
	if size[0] <= 0 || size[1] <= 0 || len(cells) == 0 {
		return Point{}, false
	}
	center := Point{size[0] / 2, size[1] / 2}
	for _, p := range cells {
		d := p.Sub(center)
		if max(d[0], -d[0], d[1], -d[1]) > ExitSize/2 {
			return Point{}, false
		}
	}
	return center, true
}

// ArenaExitProbes uses the whole central square when dimensions are available.
// Older recordings without size retain the landing-based estimate.
func (w *World) ArenaExitProbes() []Point {
	center, ok := CenteredExit(w.MapSize(), w.Confirmed)
	if !ok {
		return w.ExitProbes()
	}
	const r = ExitSize / 2
	var probes []Point
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			p := center.Add(Point{x, y})
			k := w.Grid[p].Kind
			if _, tried := w.Visits[p]; k == ExitCandidate || k == Floor && !tried {
				probes = append(probes, p)
			}
		}
	}
	return probes
}

// ExitBounds returns the bounding rectangle of a nonempty set of confirmed cells.
func ExitBounds(cells []Point) (lo, hi Point) {
	lo, hi = cells[0], cells[0]
	for _, p := range cells[1:] {
		for axis := range 2 {
			lo[axis] = min(lo[axis], p[axis])
			hi[axis] = max(hi[axis], p[axis])
		}
	}
	return lo, hi
}

// ExitProbes returns untested floor and disappearance candidates in one 5x5
// square containing all confirmations. A live endpoint is a tested cell.
func (w *World) ExitProbes() []Point {
	if len(w.Confirmed) == 0 {
		return nil
	}
	const r = ExitSize / 2
	lo, hi := ExitBounds(w.Confirmed)
	mid := Point{lo[0] + (hi[0]-lo[0])/2, lo[1] + (hi[1]-lo[1])/2}
	center := mid
	if len(w.Confirmed) > 1 {
		// Several placements can contain the same rectangle. Prefer the
		// one with the fewest known non-exit endpoints, then its midpoint.
		best := ExitSize*ExitSize + 1
		for x := hi[0] - r; x <= lo[0]+r; x++ {
			for y := hi[1] - r; y <= lo[1]+r; y++ {
				c := Point{x, y}
				tested := 0
				for dx := -r; dx <= r; dx++ {
					for dy := -r; dy <= r; dy++ {
						p := c.Add(Point{dx, dy})
						if _, ok := w.Visits[p]; ok && w.Grid[p].Kind == Floor {
							tested++
						}
					}
				}
				if tested < best || tested == best && c.Dist(mid) < center.Dist(mid) {
					best, center = tested, c
				}
			}
		}
	}
	probes := make([]Point, 0, ExitSize*ExitSize)
	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			p := center.Add(Point{dx, dy})
			k := w.Grid[p].Kind
			if _, tried := w.Visits[p]; k != ExitCandidate && (k != Floor || tried) {
				continue
			}
			for _, c := range w.Confirmed {
				d := p.Sub(c)
				if max(d[0], -d[0], d[1], -d[1]) <= r {
					probes = append(probes, p)
					break
				}
			}
		}
	}
	return probes
}
