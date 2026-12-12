package sim

import (
	"fmt"
	"math"
	"math/rand/v2"
)

// The R1/R2 floor has a period of four in both coordinates. The low two
// offsets form a 2x2 junction pad. A few links widen symmetrically to four.
// Build everything from rectangles at least 2x2, including the ring gates.
const realStride = 4

// Both edges are inclusive. At R=411 use 391..396 for the clean track
// and 196..201 for the second track (18558/60).
func realRings(r int) (inner, outer int) {
	outer = r - 15
	inner = (outer + 6) / 2
	return
}

func (a *arena) realRect(p point, w, h int) {
	for y := range h {
		for x := range w {
			a.carve(p.Add(point{x, y}))
		}
	}
}

func (a *arena) realMaze(rng *rand.Rand) {
	inner, outer := realRings(a.radius)
	for i := range a.floor {
		d := sq(a.pos(i).Sub(a.center))
		for _, hi := range [2]int{inner, outer} {
			// Include the two neighbours at each cardinal extremum, so
			// rounding the circle cannot leave a single-cell spur.
			if d >= (hi-5)*(hi-5) && d <= hi*hi+1 {
				a.floor[i] = true
			}
		}
	}
	a.realRect(a.center.Sub(point{2, 2}), 5, 5)

	// Two independent mazes. Only a subset of boundary pads gets a gate,
	// so a trip around the rim is possible but there are no radial highways.
	half := a.radius/realStride + 1
	side := 2*half + 1
	at := func(i int) point {
		return a.center.Add(point{(i%side - half) * realStride, (i/side - half) * realStride})
	}
	parent := make([]int, side*side)
	var edges []hardEdge
	var gates [3][]point // inside -> inner, belt -> inner, belt -> outer
	for i := range parent {
		p := at(i)
		d := p.Sub(a.center)
		r := math.Hypot(float64(d[0])+.5, float64(d[1])+.5)
		if r > float64(outer-8) || r > float64(inner-8) && r < float64(inner+3) {
			continue
		}
		parent[i] = i
		a.realRect(p, 2, 2)
		for _, j := range [2]int{i - 1, i - side} {
			if parent[j] != 0 {
				edges = append(edges, hardEdge{j, i})
			}
		}
		switch {
		case r <= float64(inner-8):
			if r > float64(inner-12) {
				gates[0] = append(gates[0], p)
			}
		default:
			if r <= float64(inner+7) {
				gates[1] = append(gates[1], p)
			}
			if r > float64(outer-12) {
				gates[2] = append(gates[2], p)
			}
		}
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	rng.Shuffle(len(edges), func(i, j int) { edges[i], edges[j] = edges[j], edges[i] })
	for _, edge := range edges {
		x, y := root(edge.from), root(edge.to)
		if x == y && rng.IntN(100) >= 13 {
			continue
		}
		parent[x] = y
		p := at(edge.from)
		widen := 0
		// Junctions also contribute to measured wall-to-wall widths.
		// 19% widened links gives about 84% width-two cross sections.
		if rng.IntN(100) < 19 {
			widen = 1
		}
		if edge.to-edge.from == 1 {
			a.realRect(p.Sub(point{0, widen}), 6, 2+2*widen)
		} else {
			a.realRect(p.Sub(point{widen, 0}), 2+2*widen, 6)
		}
	}
	for band, pads := range gates {
		rng.Shuffle(len(pads), func(i, j int) { pads[i], pads[j] = pads[j], pads[i] })
		count := min(len(pads), max(2, len(pads)/7))
		if a.radius < 60 {
			// The thin belt can break into several isolated grid pads.
			// Attach each component instead of sampling just a few gates.
			count = len(pads)
		}
		for _, p := range pads[:count] {
			hi := inner
			if band == 2 {
				hi = outer
			}
			// A short two-wide stem along the dominant axis reaches the
			// annulus without cutting across a second part of the maze.
			d := radialStep(p.Sub(a.center))
			if band == 1 {
				d = point{}.Sub(d)
			}
			for range 14 {
				a.realRect(p, 2, 2)
				r2 := sq(p.Sub(a.center))
				if r2 >= (hi-4)*(hi-4) && r2 < (hi-1)*(hi-1) {
					break
				}
				p = p.Add(d)
			}
		}
	}
	if a.radius < 60 {
		// There may be no intermediate grid row on a tiny test board.
		a.realRect(a.center, outer-1, 2)
	}
}

func radialStep(d point) point {
	if absHard(d[0]) > absHard(d[1]) {
		if d[0] < 0 {
			return point{-1, 0}
		}
		return point{1, 0}
	}
	if d[1] < 0 {
		return point{0, -1}
	}
	return point{0, 1}
}

func realRoomCount(r int) int {
	_, outer := realRings(r)
	return int(2 * math.Pi * float64(outer+4) / 6.5)
}

// The room population is a property of the map, independent of lobby fill.
// The old 2*teams rule cannot pack the 345-team final on this perimeter.
func (a *arena) makeRealRooms(teams int, offset float64, o *Overlay) error {
	_, outer := realRings(a.radius)
	sites := realRoomCount(a.radius)
	for i := range sites {
		t := offset + 2*math.Pi*float64(i)/float64(sites)
		r := float64(outer) + 3.75
		d := point{int(math.Round(r * math.Cos(t))), int(math.Round(r * math.Sin(t)))}
		mid, inward := a.center.Add(d), point{}.Sub(radialStep(d))
		room := room{door: mid.Add(inward).Add(inward)}
		valid := true
		for y := -2; y <= 2; y++ {
			for x := -2; x <= 2; x++ {
				p := mid.Add(point{x, y})
				if !a.inside(p) || a.open(p) || o.known(p) || o != nil && o.traps[p] != "" {
					valid = false
				}
				if absHard(x) <= 1 && absHard(y) <= 1 {
					room.hardCells = append(room.hardCells, p)
				}
			}
		}
		if !valid {
			continue
		}
		path := []point{}
		for p := room.door; !a.open(p); p = p.Add(inward) {
			if len(path) >= 8 || !a.inside(p) || o.known(p) && !o.cells[p].open {
				valid = false
				break
			}
			path = append(path, p)
		}
		if !valid {
			continue
		}
		for _, p := range room.hardCells {
			a.carve(p)
			a.group[a.index(p)] = int32(len(a.rooms) + 1)
		}
		for _, p := range path {
			a.carve(p)
		}
		a.rooms = append(a.rooms, room)
	}
	if len(a.rooms) < teams {
		return fmt.Errorf("only %d unobstructed real spawn rooms for %d teams", len(a.rooms), teams)
	}
	return nil
}
