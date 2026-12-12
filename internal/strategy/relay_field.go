package strategy

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

const (
	relayDepth        = 240
	relayBreakthrough = 215
	relayRange        = 320
	relayLongRange    = 420
	relayHorizon      = 480
	relayBlocked      = math.MaxUint16
)

func relayObstacle(w *game.World, q game.Point) bool {
	tr := w.TrapsKnown[q]
	return tr.Type == "hatch" || tr.Type == "teleport" || w.CautionAt(q)
}

// One scratch field is used successively for forward discovery, ring
// entries and descent. The blocked halo of FlatNav is never Floor.
type relayField struct {
	stamp             []uint32
	dist              []uint16
	root, queue, ring []int32
	gen               uint32
}

func (f *relayField) steps(i int) int {
	if uint(i) >= uint(len(f.stamp)) || f.gen == 0 || f.stamp[i] != f.gen || f.dist[i] == relayBlocked {
		return -1
	}
	return int(f.dist[i])
}

func (f *relayField) flood(n *FlatNav, sources []int32, limit int) {
	if len(f.stamp) != len(n.cellKind) {
		f.stamp = make([]uint32, len(n.cellKind))
		f.dist = make([]uint16, len(n.cellKind))
		f.root = make([]int32, len(n.cellKind))
	}
	f.gen++
	if f.gen == 0 {
		clear(f.stamp)
		f.gen = 1
	}
	f.queue = f.queue[:0]
	block := func(q game.Point) {
		if i := n.index(q); i >= 0 {
			f.stamp[i], f.dist[i] = f.gen, relayBlocked
		}
	}
	// Static traps are always blocked, including the entire recharge interval.
	for q, t := range n.world.TrapsKnown {
		if t.Type == "hatch" || t.Type == "teleport" {
			block(q)
		}
	}
	for q := range n.world.TempTrapCaution {
		if n.world.CautionAt(q) {
			block(q)
		}
	}
	for _, i := range sources {
		if uint(i) >= uint(len(n.cellKind)) || n.cellKind[i] != game.Floor || f.stamp[i] == f.gen {
			continue
		}
		f.stamp[i], f.dist[i], f.root[i] = f.gen, 0, i
		f.queue = append(f.queue, i)
	}
	offsets := [4]int32{int32(-n.stride), 1, int32(n.stride), -1}
	for k := 0; k < len(f.queue); k++ {
		i := f.queue[k]
		if int(f.dist[i]) >= limit {
			break
		}
		next := f.dist[i] + 1
		for _, off := range offsets {
			j := i + off
			if n.cellKind[j] != game.Floor || f.stamp[j] == f.gen {
				continue
			}
			f.stamp[j], f.dist[j], f.root[j] = f.gen, next, f.root[i]
			f.queue = append(f.queue, j)
		}
	}
}

func (f *relayField) entries(n *FlatNav) []int32 {
	f.ring = f.ring[:0]
	for _, i := range f.queue {
		depth := n.pinchRadius - radial(n.point(int(i)), n.center)
		if depth >= 15 && depth <= 20 {
			f.ring = append(f.ring, i)
		}
	}
	return f.ring
}

// Check the actual inward neighbour. A tiny sealed component, a blocked
// pinch, or a trap next to the landing cannot be a new tunnel.
func (n *FlatNav) relayFront(i int) (game.Point, bool) {
	if i < 0 || n.cellKind[i] != game.Floor {
		return game.Point{}, false
	}
	q := n.point(i)
	radius := radial(q, n.center)
	if radius >= relayDepth || relayObstacle(n.world, q) {
		return game.Point{}, false
	}
	var probe game.Point
	found := false
	var fog [12]int
	for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
		j := i + off
		u := n.point(j)
		if relayObstacle(n.world, u) {
			return game.Point{}, false
		}
		if n.cellKind[j] != game.Unknown || n.cost[j] == 0 || n.isPinch(j) || radial(u, n.center) >= radius || n.fogComponent(j, &fog) != 0 {
			continue
		}
		if !found || u.Less(probe) {
			probe, found = u, true
		}
	}
	return probe, found
}

func relayLimit(radius float64) int {
	if radius <= relayBreakthrough {
		return relayLongRange
	}
	return relayRange
}
func relayTime(steps, speed, remaining int) bool {
	return speed > 0 && steps >= 0 && (steps+speed-1)/speed+30 <= remaining
}

// Arc length on the nominal first ring, independent of radial detours.
func (n *FlatNav) ringArc(q, entry game.Point) int {
	a, b := q.Sub(n.center), entry.Sub(n.center)
	theta := math.Atan2(float64(a[0]*b[1]-a[1]*b[0]), float64(a[0]*b[0]+a[1]*b[1]))
	return int(math.Ceil(math.Abs(theta) * max(1, n.pinchRadius-18)))
}

type relayTarget struct {
	goal, entry game.Point
	score       float64
	valid, ring bool
}

func (b *relayTarget) consider(n *FlatNav, q, entry game.Point, steps int, ring bool) {
	r := radial(q, n.center)
	score := 2.2*(n.pinchRadius-r) - .22*float64(steps)
	if r <= relayBreakthrough {
		score += 120
	}
	if !b.valid || score > b.score || score == b.score && (q.Less(b.goal) || q == b.goal && entry.Less(b.entry)) {
		*b = relayTarget{goal: q, entry: entry, score: score, valid: true, ring: ring}
	}
}

// Index only potential deep frontiers. Consume no dirty entries here: the
// common navigation sync still owns the journal and all topology updates.
func (r *relayPlan) survey(w *game.World, center game.Point) {
	full := r.candidates == nil || r.center != center || r.version+uint64(len(w.DirtyCells)) != w.GridVersion
	r.center, r.version = center, w.GridVersion
	update := func(q game.Point) {
		if radial(q, center) >= relayDepth {
			return
		}
		if w.Grid[q].Kind == game.Floor {
			for _, dir := range game.Directions {
				u := q.Add(dir.Delta())
				if w.Grid[u].Kind == game.Unknown && radial(u, center) < radial(q, center) {
					r.candidates[q] = true
					return
				}
			}
		}
		delete(r.candidates, q)
	}
	if full {
		r.candidates = make(map[game.Point]bool)
		for q := range w.Grid {
			update(q)
		}
	} else {
		for _, q := range w.DirtyCells {
			if radial(q, center) > relayDepth+1 {
				continue
			}
			update(q)
			for _, dir := range game.Directions {
				update(q.Add(dir.Delta()))
			}
		}
	}
}

// Known routes have priority. Missing floor cannot be filled in using a
// mouse's history: only a reverse flood can certify the shaft of a sprint.
func (r *relayPlan) selectTarget(d *dispatch, eligible []int) relayTarget {
	n, w, f := d.nav, d.w, &r.field
	var best relayTarget
	r.sources = r.sources[:0]
	remaining := w.TurnsRemaining()
	for _, i := range eligible {
		r.sources = append(r.sources, int32(n.index(d.jobs[i].mouse.Position)))
	}
	f.flood(n, r.sources, relayHorizon)
	r.sources = r.sources[:0]
	for q := range r.candidates {
		id := n.index(q)
		steps := f.steps(id)
		rad := radial(q, n.center)
		if steps < 0 && !d.cfg.EnableRingRelay || steps > relayLimit(rad) {
			continue
		}
		if _, ok := n.relayFront(id); !ok {
			continue
		}
		if steps < 0 {
			r.sources = append(r.sources, int32(id))
			continue
		}
		for _, i := range eligible {
			m := d.jobs[i].mouse
			if radial(m.Position, n.center) > rad && relayTime(steps, m.Speed, remaining) {
				best.consider(n, q, game.Point{}, steps, false)
				break
			}
		}
	}
	if best.valid || len(r.sources) == 0 {
		return best
	}
	// Resolve equal-distance roots before flooding. A nearer ordinary
	// opening must not obscure a deeper breakthrough in the same component.
	slices.SortFunc(r.sources, func(i, j int32) int {
		a, b := n.point(int(i)), n.point(int(j))
		if a.Less(b) {
			return -1
		}
		if b.Less(a) {
			return 1
		}
		return 0
	})
	for _, deep := range [...]bool{true, false} {
		r.band = r.band[:0]
		for _, i := range r.sources {
			if (radial(n.point(int(i)), n.center) <= relayBreakthrough) == deep {
				r.band = append(r.band, i)
			}
		}
		if len(r.band) == 0 {
			continue
		}
		limit := relayRange
		if deep {
			limit = relayLongRange
		}
		f.flood(n, r.band, limit)
		for _, id := range f.entries(n) {
			entry, shaft := n.point(int(id)), int(f.dist[id])
			for _, i := range eligible {
				m := d.jobs[i].mouse
				if radial(m.Position, n.center) <= n.pinchRadius-45 {
					continue
				}
				arc := n.ringArc(m.Position, entry)
				if arc <= d.cfg.RelayRingArc && arc > m.Speed && relayTime(arc+shaft, m.Speed, remaining) {
					best.consider(n, n.point(int(f.root[id])), entry, arc+shaft, true)
				}
			}
		}
	}
	return best
}
