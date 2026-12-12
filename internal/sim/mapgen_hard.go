package sim

import (
	"fmt"
	"math"
	"math/rand/v2"
)

const (
	hardStride = 4
	hardBlock  = 18 // 72 real cells per side.
	hardRim    = 12 // Leave a band for one-way spawn entrances.
)

type hardEdge struct{ from, to int }

// The lattice controls widths: an edge can only join two pads, and never
// widens past the narrower pad. A one-cell wall separates unlinked pads.
// Macro-grid boundary corridors provide lateral travel, but a block's
// interior is primarily made of independently attached serpentine branches.
func (a *arena) hardMaze(rng *rand.Rand) {
	half := (a.radius-hardRim)/hardStride + 1
	n := 2*half + 1
	pads := make([]uint8, n*n)
	dsu := make([]int, len(pads))
	at := func(x, y int) point { return a.center.Add(point{hardStride * (x - half), hardStride * (y - half)}) }
	for y := range n {
		for x := range n {
			p := at(x, y)
			if sq(p.Sub(a.center)) > (a.radius-hardRim)*(a.radius-hardRim) && p != a.center {
				continue
			}
			i := y*n + x
			pads[i] = 3
			if rng.IntN(20) == 0 {
				pads[i] = 2
			}
			dsu[i] = i
			for dy := 0; dy < int(pads[i]); dy++ {
				for dx := 0; dx < int(pads[i]); dx++ {
					a.carve(p.Add(point{dx, dy}))
				}
			}
		}
	}
	root := func(i int) int {
		for dsu[i] != i {
			dsu[i] = dsu[dsu[i]]
			i = dsu[i]
		}
		return i
	}
	join := func(f, t int, loop bool) {
		if f < 0 || t < 0 || f >= len(pads) || t >= len(pads) || pads[f] == 0 || pads[t] == 0 {
			return
		}
		if f > t {
			f, t = t, f
		}
		r1, r2 := root(f), root(t)
		if r1 == r2 && !loop {
			return
		}
		if r1 != r2 {
			dsu[r2] = r1
		}
		w := int(min(pads[f], pads[t]))
		p := at(f%n, f/n)
		for j := 0; j < w; j++ {
			if t-f == 1 {
				for i := int(pads[f]); i < hardStride; i++ {
					a.carve(p.Add(point{i, j}))
				}
			} else {
				for i := int(pads[f]); i < hardStride; i++ {
					a.carve(p.Add(point{j, i}))
				}
			}
		}
	}
	boundary := func(v int) bool { return (v-half)%hardBlock == 0 }
	var unused []hardEdge
	floorBlock := func(v int) int {
		x := v - half
		if x < 0 {
			x -= hardBlock - 1
		}
		return x / hardBlock
	}
	type blockPlan struct {
		x0, y0               int
		swap, reverse, giant bool
	}
	node := func(b blockPlan, u, v int) int {
		if b.reverse {
			u = hardBlock - u
		}
		if b.swap {
			u, v = v, u
		}
		x, y := b.x0+u, b.y0+v
		if x < 0 || x >= n || y < 0 || y >= n {
			return -1
		}
		return y*n + x
	}
	var blocks []blockPlan
	protected := make(map[point]bool)
	for y0 := half - ((half/hardBlock)+1)*hardBlock; y0 < n; y0 += hardBlock {
		for x0 := half - ((half/hardBlock)+1)*hardBlock; x0 < n; x0 += hardBlock {
			if x0+hardBlock < 0 || y0+hardBlock < 0 {
				continue
			}
			b := blockPlan{x0: x0, y0: y0, swap: rng.IntN(2) == 0, reverse: rng.IntN(2) == 0}
			full := true
			for _, pair := range [][2]int{{1, 1}, {1, hardBlock - 1}, {hardBlock - 1, 1}, {hardBlock - 1, hardBlock - 1}, {0, hardBlock / 2}} {
				i := node(b, pair[0], pair[1])
				if i < 0 || pads[i] == 0 {
					full = false
					break
				}
			}
			bx, by := floorBlock(x0), floorBlock(y0)
			// Checkerboard eligibility means opposing blocks are never
			// both protected, leaving a side available for backbone bends.
			if full && (bx+by)%2 == 0 && rng.IntN(4) == 0 {
				b.giant = true
				protected[point{bx, by}] = true
			}
			blocks = append(blocks, b)
		}
	}
	// Every retained macro span notches once, with a one-pad dogleg
	// on alternating sides. Keep the walls on the straight route.
	// Dogleg edges retain the same width guarantee as ordinary joins.
	pad := func(x, y int) bool { return x >= 0 && y >= 0 && x < n && y < n && pads[y*n+x] > 0 }
	dogleg := func(x, y, dx, dy int) {
		f, t := y*n+x, (y+dy)*n+x+dx
		u, v := x, y
		if dy != 0 {
			u, v = y, x
		}
		block, cross := floorBlock(u), floorBlock(v)
		lane := u - half - block*hardBlock
		bend := 5 + absHard(block*7+cross*3)%9
		if lane == bend {
			step := 1
			if (block+cross)%2 != 0 {
				step = -1
			}
			for _, sign := range [2]int{step, -step} {
				sx, sy := dy*sign, dx*sign
				if pad(x+sx, y+sy) && pad(x+dx+sx, y+dy+sy) && !protected[point{floorBlock(x + sx), floorBlock(y + sy)}] {
					j := f + sy*n + sx
					k := t + sy*n + sx
					join(f, j, true)
					join(j, k, true)
					join(k, t, true)
					return
				}
			}
		}
		join(f, t, true)
	}
	for y := range n {
		for x := range n {
			f := y*n + x
			if pads[f] == 0 {
				continue
			}
			if x+1 < n && pads[f+1] != 0 {
				unused = append(unused, hardEdge{f, f + 1})
				// Omit entire selected macro edges, not isolated cells.
				// Adjacent T junctions remain reachable via another macro edge.
				if boundary(y) && (y == half || (floorBlock(y)+floorBlock(x))%3 != 0) {
					dogleg(x, y, 1, 0)
				}
			}
			if y+1 < n && pads[f+n] != 0 {
				unused = append(unused, hardEdge{f, f + n})
				if boundary(x) {
					dogleg(x, y, 0, 1)
				}
			}
		}
	}
	for _, b := range blocks {
		padAt := func(u, v int) int { return node(b, u, v) }
		// Some full blocks form a single much larger peninsula. A
		// center spine carries shorter U branches on both sides; the
		// one entrance is at the middle of a side far from the spine.
		if b.giant {
			mid := hardBlock / 2
			for v := 1; v < hardBlock-1; v++ {
				join(padAt(mid, v), padAt(mid, v+1), false)
			}
			join(padAt(0, mid), padAt(1, mid), false)
			for v := 1; v < hardBlock; v += 2 {
				for _, span := range [][3]int{{1, mid - 1, -1}, {mid + 1, hardBlock - 1, 1}} {
					lo, hi, side := span[0], span[1], span[2]
					for u := lo; u < hi; u++ {
						join(padAt(u, v), padAt(u+1, v), false)
						if v+1 < hardBlock {
							join(padAt(u, v+1), padAt(u+1, v+1), false)
						}
					}
					if v+1 < hardBlock {
						tip := max(lo, hi)
						if side == -1 {
							tip = lo
						}
						join(padAt(tip, v), padAt(tip, v+1), false)
					}
					join(padAt(mid, v), padAt(mid+side, v), false)
				}
			}
			continue
		}
		// Each pair of runs uses a U-turn rather than an exit at the
		// far wall. A full branch fits within 72 cells, with its leaf
		// about 130 walking cells from the single intended entrance.
		for v := 1; v < hardBlock; v += 2 {
			for u := 1; u < hardBlock-1; u++ {
				join(padAt(u, v), padAt(u+1, v), false)
				if v+1 < hardBlock {
					join(padAt(u, v+1), padAt(u+1, v+1), false)
				}
			}
			if v+1 < hardBlock {
				join(padAt(hardBlock-1, v), padAt(hardBlock-1, v+1), false)
			}
			join(padAt(0, v), padAt(1, v), false)
		}
	}
	// At a circular boundary, a clipped U can have no connection. Add
	// only edges that merge components; never punch a shortcut into an
	// already connected peninsula while repairing the rim.
	rng.Shuffle(len(unused), func(i, j int) { unused[i], unused[j] = unused[j], unused[i] })
	for _, e := range unused {
		join(e.from, e.to, false)
	}
	for y := -2; y <= 2; y++ {
		for x := -2; x <= 2; x++ {
			a.carve(a.center.Add(point{x, y}))
		}
	}
}

const (
	hardRoomSquare = iota
	hardRoomFive
	hardRoomNine
	hardRoomStaggered
	hardRoomShapes
)

func hardRoomShape(shape int) (depth, width int) {
	switch shape {
	case hardRoomFive:
		return 1, 5
	case hardRoomNine:
		return 1, 9
	case hardRoomStaggered:
		return 2, 9
	default:
		return 3, 3
	}
}

// Hard rooms are idealized versions of the observed templates. The single
// door is immediately beyond the group's body; the corridor does not count
// as a spawn cell (crossing the door grants immunity).
func (a *arena) makeHardRooms(teams int, offset float64, firstShape int, o *Overlay) error {
	wanted := max(4, 2*teams)
	sites := int(2 * math.Pi * float64(a.radius-5) / 6)
	if sites < wanted {
		return fmt.Errorf("diameter %d has room for fewer than %d spawn rooms", a.size, wanted)
	}
	reserved := make([]bool, len(a.floor))
	chosen := make([]bool, sites)
	for pass := 0; pass < 2; pass++ {
		count := wanted
		if pass == 1 {
			count = sites
		}
		for k := range count {
			site := k * sites / count
			if chosen[site] {
				continue
			}
			chosen[site] = true
			shape := (len(a.rooms) + firstShape) % hardRoomShapes
			angle := offset + 2*math.Pi*float64(site)/float64(sites)
			c, s := math.Cos(angle), math.Sin(angle)
			in := point{}
			if math.Abs(c) > math.Abs(s) {
				in[0] = -int(math.Copysign(1, c))
			} else {
				in[1] = -int(math.Copysign(1, s))
			}
			side := point{-in[1], in[0]}
			mid := a.center.Add(point{int(math.Round(float64(a.radius-5) * c)), int(math.Round(float64(a.radius-5) * s))})
			at := func(d, k int) point { return mid.Add(point{d*in[0] + k*side[0], d*in[1] + k*side[1]}) }
			depth, width := hardRoomShape(shape)
			// Synthetic seven-person variants: enlarge only the short line.
			// Reserve its full footprint before checking and carving the single door.
			if a.seven && shape == hardRoomFive {
				width = 7
			}
			var rm room
			rm.door = at(1, 0)
			valid := true
			for d := -depth; d <= 1; d++ {
				for k := -width/2 - 1; k <= width/2+1; k++ {
					p := at(d, k)
					// A recorded trap can lack a corresponding floor sighting.
					// Don't overwrite it with a synthetic room or a sealed wall.
					if !a.inside(p) || o.known(p) || (a.finals && o != nil && o.traps[p] != "") || reserved[a.index(p)] || a.open(p) {
						valid = false
						continue
					}
					if d > -depth && d <= 0 && absHard(k) <= width/2 {
						rm.hardCells = append(rm.hardCells, p)
					}
				}
			}
			// The finals margin applies to generated hatches only. Recorded
			// hazards near a room are evidence, not a reason to clear the area.
			if !valid || !a.finals && o.nearHazard(mid, at) {
				continue
			}
			if shape == hardRoomStaggered {
				// The five spawn placements from the recorded T832 witness in a
				// two-lane envelope; the full room body is a hypothesis.
				for _, slot := range [...]point{{1, 2}, {1, 5}, {1, 0}, {1, 7}, {0, 8}} {
					rm.hardSlots = append(rm.hardSlots, at(slot[0]-1, slot[1]-4))
				}
				if a.seven {
					// Two free positions on the rear row; no extra RNG draws.
					rm.hardSlots = append(rm.hardSlots, at(-1, -4), at(-1, -3))
				}
			}
			// Widen immediately outside the door, on the rim only.
			// Stop as soon as both lanes reach existing floor; carving
			// through an existing tile would shortcut its route.
			lanes := []point{rm.door}
			found := false
			for d := 2; d <= a.radius; d++ {
				p, q := at(d, 0), at(d, 1)
				if !a.inside(p) || !a.inside(q) || reserved[a.index(p)] || reserved[a.index(q)] {
					break
				}
				if (o.known(p) && !o.cells[p].open) || (o.known(q) && !o.cells[q].open) {
					break
				}
				lanes = append(lanes, p, q)
				if a.open(p) && a.open(q) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
			for d := -depth; d <= 1; d++ {
				for k := -width/2 - 1; k <= width/2+1; k++ {
					reserved[a.index(at(d, k))] = true
				}
			}
			for _, p := range rm.hardCells {
				a.carve(p)
				a.group[a.index(p)] = int32(len(a.rooms) + 1)
			}
			for _, p := range lanes {
				a.carve(p)
				reserved[a.index(p)] = true
			}
			a.rooms = append(a.rooms, rm)
			if len(a.rooms) == wanted {
				return nil
			}
		}
	}
	// The wider hard templates may use more perimeter than legacy rooms
	// on small smoke-test boards. Keep a spare site rather than rejecting
	// a valid setup solely because there is not a second room per team.
	required := max(4, teams+1)
	if len(a.rooms) >= required {
		return nil
	}
	return fmt.Errorf("observations and geometry leave space for only %d of at least %d live-hard spawn rooms", len(a.rooms), required)
}

func absHard(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
