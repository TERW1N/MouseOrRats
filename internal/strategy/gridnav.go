package strategy

import (
	"context"
	"math"

	"datsescape/internal/game"
)

const (
	floorCost              = 10
	fogCost                = 13
	pinchUnknownCost       = 650
	trapPenalty            = 300
	localRadius            = 25
	bucketCount            = 1024 // Power of two, strictly greater than the largest edge (650 + 300).
	spawnFlag              = 1 << 15
	pinchFlag              = 1 << 16
	unreachable      int32 = math.MaxInt32
)

// FlatNav belongs to one planner. A blocked one-cell halo lets the wave visit
// four neighbours without wrapping across rows or checking map coordinates.
type FlatNav struct {
	world                                          *game.World
	round                                          string
	version                                        uint64
	origin, center                                 game.Point
	width, height, stride                          int
	radius                                         float64
	pinchCenter                                    game.Point
	pinchRadius                                    float64
	cellKind                                       []game.CellKind
	cost                                           []int32 // Entry weight plus spawnFlag and pinchFlag. Zero is impassable.
	dist                                           []int32 // Starts as a copy of cost. Discovered cells hold -(distance+1).
	gen                                            uint32
	buckets                                        [bucketCount][]int32
	settledThrough                                 int32
	goals                                          []game.Point
	mouseCells                                     []int
	activeTraps                                    map[game.Point]bool
	shortSweeps                                    map[shortSweep]bool
	fogRefresh                                     []int
	key, cachedKey                                 waveKey
	cached                                         bool
	exhausted, relaxedPinch, extended              bool
	pinchSeeds                                     []pinchSeed // First strict offers, in nondecreasing distance order.
	probeQueue                                     []int
	pinchState                                     []uint8 // For this exhausted field: probed component or continuation cell.
	continuations, probes, waveVisits, probeVisits uint64
}

type pinchSeed struct {
	cell     int
	distance int32
}

type waveKey struct {
	round                                      string
	mapVersion                                 uint64
	mapSize                                    [2]int
	goalsHash, cfgWeightsHash, activeTrapsHash uint64
	relaxedPinch                               bool
}

const hashOffset uint64 = 14695981039346656037

func hashWord(h, word uint64) uint64 { return (h ^ word) * 1099511628211 }
func hashPoint(h uint64, p game.Point) uint64 {
	return hashWord(hashWord(h, uint64(p[0])), uint64(p[1]))
}

func weightsHash(cfg game.Config) uint64 {
	w := cfg.Weights
	h := hashOffset
	for _, v := range [...]float64{cfg.RadialWeight, w.Coins, w.Cheese, w.Bag, w.Boots, w.Belt, w.Armor, w.Cap, w.Frontier, w.CenterProgress} {
		h = hashWord(h, math.Float64bits(v))
	}
	return h
}

func (n *FlatNav) index(p game.Point) int {
	x, y := p[0]-n.origin[0], p[1]-n.origin[1]
	if uint(x) >= uint(n.width) || uint(y) >= uint(n.height) {
		return -1
	}
	return (y+1)*n.stride + x + 1
}

func (n *FlatNav) point(i int) game.Point {
	return game.Point{n.origin[0] + i%n.stride - 1, n.origin[1] + i/n.stride - 1}
}

func (n *FlatNav) loadCell(w *game.World, p game.Point) {
	i := n.index(p)
	if i < 0 {
		return
	}
	kind := w.Grid[p].Kind
	n.cellKind[i] = kind
	cost := int32(floorCost)
	switch kind {
	case game.Wall:
		cost = 0
	case game.Unknown:
		center, radius := n.center, n.radius
		if w.MapSize() != [2]int{} {
			center, radius = n.pinchCenter, n.pinchRadius+1
		}
		d := p.Sub(center)
		cost = 0
		if float64(d[0]*d[0]+d[1]*d[1]) <= radius*radius {
			cost = fogCost
		}
	}
	if cost != 0 && n.activeTraps[p] {
		cost += trapPenalty
	}
	if kind == game.Spawn {
		cost |= spawnFlag
	}
	n.cost[i] = cost
	n.dist[i] = 0
}

// Changes to membership invalidate the field directly as well as updating
// its set hash. Rearming a trap does not require a new cell observation.
func (n *FlatNav) syncActiveTraps(w *game.World, full bool) uint64 {
	var trapsHash uint64
	for p, tr := range w.TrapsKnown {
		if (tr.Type == "hatch" || tr.Type == "teleport") && w.TurnNo >= tr.ActiveAgainTurn {
			// Addition makes this set digest independent of Go map iteration order.
			trapsHash += hashPoint(hashOffset, p)
			if !n.activeTraps[p] {
				n.activeTraps[p] = true
				if !full {
					if i := n.index(p); i >= 0 && n.cost[i] != 0 {
						n.cost[i] += trapPenalty
					}
					n.cached = false
				}
			}
		}
	}
	for p := range n.activeTraps {
		tr, ok := w.TrapsKnown[p]
		if !ok || w.TurnNo < tr.ActiveAgainTurn || tr.Type != "hatch" && tr.Type != "teleport" {
			delete(n.activeTraps, p)
			if i := n.index(p); !full && i >= 0 && n.entryCost(i) >= trapPenalty {
				n.cost[i] -= trapPenalty
			}
			n.cached = false
		}
	}
	return trapsHash
}

func navigationArea(w *game.World, cfg game.Config) (center game.Point, radius float64) {
	center, radius = w.Estimate.Center, w.Estimate.Radius
	size := w.MapSize()
	if len(w.Confirmed) > 0 && w.Estimate.Method != "arena size" {
		lo, hi := game.ExitBounds(w.Confirmed)
		center = game.Point{lo[0] + (hi[0]-lo[0])/2, lo[1] + (hi[1]-lo[1])/2}
	} else if !w.Estimate.Valid {
		if size != [2]int{} {
			center = game.Point{size[0] / 2, size[1] / 2}
			radius = float64(min(size[0], size[1]) / 2)
		} else if cfg.PriorCenter != nil {
			center = *cfg.PriorCenter
		} else if len(w.Mice) > 0 {
			center = miceByID(w.Mice)[0].Position
		}
	}
	if radius <= 0 {
		radius = cfg.InitialRadius
	}
	return center, radius
}

func (n *FlatNav) sync(w *game.World, cfg game.Config) {
	center, radius := navigationArea(w, cfg)
	size := w.MapSize()
	pinchCenter, pinchRadius := center, radius
	if size != [2]int{} {
		pinchCenter, pinchRadius = game.Point{size[0] / 2, size[1] / 2}, float64(min(size[0], size[1])/2)
	}
	pinchChanged := n.pinchCenter != pinchCenter || n.pinchRadius != pinchRadius
	n.pinchCenter, n.pinchRadius = pinchCenter, pinchRadius
	radius += 15
	newWorld := w != n.world || w.RoundID != n.round
	full := newWorld || pinchChanged || center != n.center || radius != n.radius ||
		n.version != w.GridVersion && n.version+uint64(len(w.DirtyCells)) != w.GridVersion
	extent := int(math.Ceil(radius))
	origin := n.origin
	width, height := n.width, n.height
	if size != [2]int{} {
		origin, width, height = game.Point{}, size[0], size[1]
	} else {
		lo, hi := center.Sub(game.Point{extent, extent}), center.Add(game.Point{extent, extent})
		include := func(p game.Point) {
			for axis := range 2 {
				lo[axis], hi[axis] = min(lo[axis], p[axis]), max(hi[axis], p[axis])
			}
		}
		for _, m := range w.Mice {
			include(m.Position)
		}
		for _, p := range w.DirtyCells {
			include(p)
		}
		if full {
			for p := range w.Grid {
				include(p)
			}
			for p := range w.TrapsKnown {
				include(p)
			}
		}
		if newWorld || n.key.mapSize != size || n.index(lo) < 0 || n.index(hi) < 0 {
			width = 1024
			origin = game.Point{min(0, lo[0]), min(0, lo[1])}
			if !newWorld && n.key.mapSize == size {
				width = 2 * n.width
				for a := range 2 {
					origin[a] = min(n.origin[a], lo[a])
					hi[a] = max(hi[a], n.origin[a]+n.width-1)
				}
			}
			for hi[0]-origin[0] >= width || hi[1]-origin[1] >= width {
				width *= 2
			}
			height = width
		}
	}
	full = full || n.key.mapSize != size || origin != n.origin || width != n.width || height != n.height
	if width != n.width || height != n.height {
		n.width, n.height, n.stride = width, height, width+2
		count := n.stride * (height + 2)
		n.cellKind = make([]game.CellKind, count)
		n.cost = make([]int32, count)
		n.dist = make([]int32, count)
	}
	n.world, n.round, n.origin, n.center, n.radius = w, w.RoundID, origin, center, radius
	if full || len(w.DirtyCells) > 0 {
		n.cached = false
	}
	if full {
		n.activeTraps = make(map[game.Point]bool)
	}
	trapsHash := n.syncActiveTraps(w, full)
	n.key = waveKey{round: w.RoundID, mapVersion: w.GridVersion, mapSize: size, cfgWeightsHash: weightsHash(cfg), activeTrapsHash: trapsHash}
	if full {
		clear(n.cellKind)
		clear(n.cost)
		clear(n.dist)
		fillRow := func(x, y, length int) {
			i := n.index(game.Point{x, y})
			for j := range length {
				n.cost[i+j] = fogCost
			}
		}
		c, r := center, radius
		if size != [2]int{} {
			c, r = pinchCenter, pinchRadius+1
		}
		extent := int(math.Ceil(r))
		for y := max(origin[1], c[1]-extent); y <= min(origin[1]+height-1, c[1]+extent); y++ {
			dy := float64(y - c[1])
			if squared := r*r - dy*dy; squared >= 0 {
				dx := int(math.Sqrt(squared))
				left, right := max(origin[0], c[0]-dx), min(origin[0]+width-1, c[0]+dx)
				fillRow(left, y, right-left+1)
			}
		}
		for p := range w.Grid {
			n.loadCell(w, p)
		}
		for p := range n.activeTraps {
			n.loadCell(w, p)
		}
		for p, cell := range w.Grid {
			if cell.Kind == game.Wall {
				i := n.index(p)
				if i < 0 {
					continue
				}
				for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
					n.refreshFog(i + off)
				}
			}
		}
	} else {
		// Remember every member of an old pocket before an opening can join
		// it to a large fog region (the new flood stops at its thirteenth cell).
		n.fogRefresh = n.fogRefresh[:0]
		for _, p := range w.DirtyCells {
			i := n.index(p)
			kind := w.Grid[p].Kind
			if i < 0 || n.cellKind[i] == kind {
				continue
			}
			// Diagonals can change whether an open W ? W shadow belongs to
			// a longer parallel passage. The zero-cost halo is within these bounds.
			for _, off := range [...]int{0, -n.stride, 1, n.stride, -1, -n.stride - 1, -n.stride + 1, n.stride - 1, n.stride + 1} {
				j := i + off
				n.fogRefresh = append(n.fogRefresh, j)
				// A newly unknown tile can also turn a previously unflagged
				// small component into open fog with individual W ? W shadows.
				if n.cost[j]&pinchFlag != 0 || kind == game.Unknown && n.cellKind[j] == game.Unknown && n.cost[j] != 0 {
					var old [12]int
					if count := n.fogComponent(j, &old); count > 0 {
						n.fogRefresh = append(n.fogRefresh, old[:count]...)
					}
				}
			}
		}
		for _, p := range w.DirtyCells {
			i := n.index(p)
			if i >= 0 && n.cellKind[i] != w.Grid[p].Kind {
				n.loadCell(w, p)
			}
		}
		for _, i := range n.fogRefresh {
			n.refreshFog(i)
		}
	}
	if newWorld {
		n.shortSweeps = nil
	}
	if cfg.EnablePelotonFix || len(n.shortSweeps) > 0 {
		n.syncShortSweeps(w, cfg.EnablePelotonFix, full || len(w.DirtyCells) > 0)
	}
	n.version = w.GridVersion
	w.DirtyCells = w.DirtyCells[:0]
}

// In a full round trip the ball crosses every floor cell, regardless of phase.
type shortSweep struct {
	first, step game.Point
	length      int
}

func (n *FlatNav) shortSweepAt(p, step game.Point) shortSweep {
	i := n.index(p)
	if i < 0 || step == (game.Point{}) || n.cellKind[i] != game.Floor {
		return shortSweep{}
	}
	if step[0] < 0 || step[1] < 0 {
		step = (game.Point{}).Sub(step)
	}
	stride := step[0] + step[1]*n.stride
	s := shortSweep{p, step, 1}
	for _, delta := range [...]int{-stride, stride} {
		j := i + delta
		for n.cellKind[j] == game.Floor {
			s.length++
			if 2*(s.length-1) > game.BallSpeed {
				return shortSweep{}
			}
			if delta < 0 {
				s.first = s.first.Sub(step)
			}
			j += delta
		}
		if n.cellKind[j] != game.Wall {
			return shortSweep{}
		}
	}
	return s
}

func (n *FlatNav) syncShortSweeps(w *game.World, enabled, changed bool) {
	if changed || !enabled {
		for s := range n.shortSweeps {
			if enabled && n.shortSweepAt(s.first, s.step) == s {
				continue
			}
			delete(n.shortSweeps, s)
			n.cached = false
			q := s.first
			for range s.length {
				if i := n.index(q); i >= 0 && n.cellKind[i] == game.Floor {
					n.loadCell(w, q)
				}
				q = q.Add(s.step)
			}
		}
	}
	if !enabled {
		return
	}
	for _, tr := range w.Traps {
		if tr.Type != "ball" || !tr.Active {
			continue
		}
		s := n.shortSweepAt(tr.Position, tr.Facing.Delta())
		if s.length > 0 && !n.shortSweeps[s] {
			if n.shortSweeps == nil {
				n.shortSweeps = make(map[shortSweep]bool)
			}
			n.shortSweeps[s] = true
			n.cached, changed = false, true
		}
	}
	if changed {
		for s := range n.shortSweeps {
			i, stride := n.index(s.first), s.step[0]+s.step[1]*n.stride
			for range s.length {
				n.cost[i] = 0
				i += stride
			}
		}
	}
}

func (n *FlatNav) pinchInterior(i int) bool {
	return pinchInterior(n.point(i), n.pinchCenter, n.pinchRadius)
}

func pinchInterior(p, center game.Point, radius float64) bool {
	d := p.Sub(center)
	r := radius - 25
	return r > 0 && float64(d[0]*d[0]+d[1]*d[1]) < r*r &&
		max(d[0], -d[0], d[1], -d[1]) > game.ExitSize/2+1
}

// The deadline command precedes global sync. For its few unknown endpoints
// use exactly the same pocket classifier on a bounded patch of current cells.
// Twelve edges from the query cover every possible member plus its neighbours.
func (d *dispatch) blockedFog(p game.Point) bool {
	n, w := d.nav, d.w
	if d.fieldReady {
		return !n.passable(n.index(p))
	}
	size := w.MapSize()
	var center game.Point
	var radius float64
	if size != [2]int{} {
		center, radius = game.Point{size[0] / 2, size[1] / 2}, float64(min(size[0], size[1])/2)
	} else {
		center, radius = navigationArea(w, d.cfg)
	}
	if !pinchInterior(p, center, radius) {
		return false
	}
	if n != nil && n.world == w && n.round == w.RoundID && n.key.mapSize == size && n.version == w.GridVersion &&
		len(w.DirtyCells) == 0 && n.pinchCenter == center && n.pinchRadius == radius {
		i := n.index(p)
		return i >= 0 && n.isPinch(i)
	}
	const reach, stride = 12, 27
	var kinds [stride * stride]game.CellKind
	var costs [stride * stride]int32
	origin := p.Sub(game.Point{reach, reach})
	patch := FlatNav{origin: origin, width: 2*reach + 1, height: 2*reach + 1, stride: stride,
		pinchCenter: center, pinchRadius: radius, cellKind: kinds[:], cost: costs[:]}
	for y := 0; y < patch.height; y++ {
		for x := 0; x < patch.width; x++ {
			i := (y+1)*stride + x + 1
			kinds[i] = w.Grid[origin.Add(game.Point{x, y})].Kind
			costs[i] = fogCost
		}
	}
	i := patch.index(p)
	patch.refreshFog(i)
	return patch.isPinch(i)
}

// Returns zero immediately on discovery of a thirteenth cell or open map edge.
func (n *FlatNav) fogComponent(start int, cells *[12]int) int {
	cells[0] = start
	count := 1
	for k := 0; k < count; k++ {
		for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
			j := cells[k] + off
			if n.cellKind[j] != game.Unknown {
				continue
			}
			if n.cost[j] == 0 {
				return 0
			}
			seen := false
			for _, id := range cells[:count] {
				if id == j {
					seen = true
					break
				}
			}
			if !seen {
				if count == len(cells) {
					return 0
				}
				cells[count] = j
				count++
			}
		}
	}
	return count
}

// All floor contacts must share a face normal and form one contiguous run.
func (n *FlatNav) closedPocket(cells []int) bool {
	normal, line, lo, hi, count := 0, 0, 0, 0, 0
	for _, i := range cells {
		if !n.pinchInterior(i) {
			return false
		}
		for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
			j := i + off
			switch n.cellKind[j] {
			case game.Wall, game.Unknown:
				continue
			case game.Floor:
			default:
				return false
			}
			axis, along := j/n.stride, j%n.stride
			if off == 1 || off == -1 {
				axis, along = along, axis
			}
			if count == 0 {
				normal, line, lo, hi = off, axis, along, along
			}
			if normal != off || line != axis {
				return false
			}
			lo, hi, count = min(lo, along), max(hi, along), count+1
		}
	}
	return count == 0 || hi-lo+1 == count
}

func (n *FlatNav) refreshFog(i int) {
	if n.cellKind[i] != game.Unknown || n.cost[i] == 0 || !n.pinchInterior(i) {
		return
	}
	var cells [12]int
	count := n.fogComponent(i, &cells)
	cost := int32(fogCost)
	if count == 0 {
		// Keep the existing isolated W ? W shadow at an open frontier.
		// A run of parallel walls can instead be an actual long passage.
		for _, axes := range [...][2]int{{1, n.stride}, {n.stride, 1}} {
			side, along := axes[0], axes[1]
			flanked := func(j int) bool { return n.cellKind[j-side] == game.Wall && n.cellKind[j+side] == game.Wall }
			if flanked(i) && !flanked(i-along) && !flanked(i+along) {
				cost = pinchFlag | pinchUnknownCost
			}
		}
		count = 1
	} else if n.closedPocket(cells[:count]) {
		cost = pinchFlag | pinchUnknownCost
	}
	for _, j := range cells[:count] {
		n.cost[j] = cost
		if n.activeTraps[n.point(j)] {
			n.cost[j] += trapPenalty
		}
	}
}

func (n *FlatNav) distance(i int) int32 {
	if i >= 0 {
		if d := -n.dist[i] - 1; d >= 0 && d <= n.settledThrough &&
			(!n.extended || n.relaxedPinch || n.pinchState[i] != pinchReached) {
			return d
		}
	}
	return unreachable
}

func (n *FlatNav) sources(w *game.World) {
	n.goals = n.goals[:0]
	if len(w.Confirmed) > 0 {
		n.goals = append(n.goals, w.Confirmed...)
		for _, p := range w.ArenaExitProbes() {
			if _, tried := w.Visits[p]; !tried && w.Grid[p].Kind == game.Floor {
				n.goals = append(n.goals, p)
			}
		}
		return
	}
	for x := -game.ExitSize / 2; x <= game.ExitSize/2; x++ {
		for y := -game.ExitSize / 2; y <= game.ExitSize/2; y++ {
			p := n.center.Add(game.Point{x, y})
			if i := n.index(p); i >= 0 && n.cellKind[i] != game.Wall && n.cellKind[i] != game.Spawn {
				n.goals = append(n.goals, p)
			}
		}
	}
}

func (n *FlatNav) isPinch(i int) bool { return n.cost[i]&pinchFlag != 0 }
func (n *FlatNav) passable(i int) bool {
	return uint(i) < uint(len(n.cost)) && n.cost[i] != 0 && (n.relaxedPinch || !n.isPinch(i))
}
func (n *FlatNav) entryCost(i int) int32 { return n.cost[i] &^ (spawnFlag | pinchFlag) }

func (n *FlatNav) baseCost(i int) int32 {
	cost := n.entryCost(i)
	if cost >= trapPenalty && n.activeTraps[n.point(i)] {
		cost -= trapPenalty
	}
	return cost
}

// All reverse edges leaving i charge the same forward entry cost, cost[i].
// Schedule its offer to all predecessors at dist[i]+cost[i]. Dial extracts
// offers in increasing order, so a predecessor's FIRST offer is its exact
// distance. Every reachable cell enters the queue once, even at trap edges.
func (n *FlatNav) wave(ctx context.Context, w *game.World) {
	n.sources(w)
	h := hashOffset
	for _, p := range n.goals {
		h = hashPoint(h, p)
	}
	n.key.goalsHash = h
	n.key.relaxedPinch = n.relaxedPinch
	if n.cached && n.key == n.cachedKey {
		if n.exhausted {
			n.selectPinchMode(ctx, w)
			return
		}
		covered := true
		for _, m := range w.Mice {
			if m.HP > 0 && n.distance(n.index(m.Position)) == unreachable {
				covered = false
				break
			}
		}
		if covered {
			return
		}
	}
	n.cached = false
	n.relaxedPinch, n.extended = false, false
	n.key.relaxedPinch = false
	n.pinchSeeds = n.pinchSeeds[:0]
	n.pinchState = n.pinchState[:0]
	n.gen++
	if n.gen == 0 {
		n.gen = 1
	}
	copy(n.dist, n.cost)
	for i := range n.buckets {
		n.buckets[i] = n.buckets[i][:0]
	}
	n.settledThrough = 0
	queued := 0
	for _, p := range n.goals {
		i := n.index(p)
		if i < 0 || n.dist[i] <= 0 {
			continue
		}
		if n.isPinch(i) {
			n.dist[i] = 0
			n.pinchSeeds = append(n.pinchSeeds, pinchSeed{i, 0})
			continue
		}
		n.dist[i] = -1
		b := n.entryCost(i) & (bucketCount - 1)
		n.buckets[b] = append(n.buckets[b], int32(i))
		queued++
	}
	n.mouseCells = n.mouseCells[:0]
	for _, m := range w.Mice {
		i := n.index(m.Position)
		if m.HP > 0 && n.distance(i) == unreachable {
			n.mouseCells = append(n.mouseCells, i)
		}
	}
	limit := unreachable
	if len(n.mouseCells) == 0 {
		limit = localRadius * floorCost
	}
	n.exhausted = n.settle(ctx, w, queued, limit, nil)
	if ctx.Err() != nil {
		return
	}
	n.cachedKey, n.cached = n.key, true
	if n.exhausted {
		n.selectPinchMode(ctx, w)
	}
}

const (
	pinchProbed = 1 + iota
	pinchReached
)

// Once strict Dial drains, a zero in dist at a traversable pinch is exactly
// its boundary. Search only the missing mouse's component. A failed probe
// marks the whole component, so even a different mouse or position is free.
func (n *FlatNav) reachesPinchBoundary(ctx context.Context, start int) bool {
	if len(n.pinchState) == 0 {
		if cap(n.pinchState) < len(n.cost) {
			n.pinchState = make([]uint8, len(n.cost))
		} else {
			n.pinchState = n.pinchState[:len(n.cost)]
			clear(n.pinchState)
		}
	}
	if n.pinchState[start] == pinchProbed {
		return false
	}
	n.probes++
	// Open fog often has a direct path to the strict boundary. Prove
	// connectivity along either bend before flooding an entire component.
	origin := n.point(start)
	nearest := n.pinchSeeds[0].cell
	best := origin.Dist(n.point(nearest))
	for k, seed := range n.pinchSeeds[1:] {
		if k&255 == 0 && ctx.Err() != nil {
			return false
		}
		if d := origin.Dist(n.point(seed.cell)); d < best {
			best, nearest = d, seed.cell
		}
	}
	goal := n.point(nearest)
	for _, horizontalFirst := range [...]bool{true, false} {
		p, i := origin, start
		for p != goal {
			if p[0] != goal[0] && (horizontalFirst || p[1] == goal[1]) {
				dx := 1
				if p[0] > goal[0] {
					dx = -1
				}
				p[0], i = p[0]+dx, i+dx
			} else {
				dy := 1
				if p[1] > goal[1] {
					dy = -1
				}
				p[1], i = p[1]+dy, i+dy*n.stride
			}
			if n.cost[i] == 0 || n.cellKind[i] == game.Spawn || n.dist[i] < 0 {
				break
			}
			if i == nearest {
				return true
			}
		}
	}
	n.probeQueue = append(n.probeQueue[:0], start)
	n.pinchState[start] = pinchProbed
	for k := 0; k < len(n.probeQueue); k++ {
		if k&255 == 0 && ctx.Err() != nil {
			return false
		}
		i := n.probeQueue[k]
		n.probeVisits++
		if n.dist[i] == 0 && n.isPinch(i) {
			return true
		}
		for _, off := range [...]int{-n.stride, 1, n.stride, -1} {
			j := i + off
			if n.cost[j] != 0 && n.cellKind[j] != game.Spawn && n.dist[j] >= 0 && n.pinchState[j] == 0 {
				n.pinchState[j] = pinchProbed
				n.probeQueue = append(n.probeQueue, j)
			}
		}
	}
	return false
}

func (n *FlatNav) selectPinchMode(ctx context.Context, w *game.World) {
	n.relaxedPinch = false
	if len(n.pinchSeeds) > 0 {
		for _, m := range w.Mice {
			i := n.index(m.Position)
			state := w.MouseSpawn[m.ID]
			if m.HP <= 0 || i < 0 || n.cost[i] == 0 || state == game.SpawnInside ||
				state == game.SpawnUnknown && n.cellKind[i] == game.Spawn || n.distance(i) != unreachable {
				continue
			}
			if n.extended {
				if n.pinchState[i] == pinchReached {
					n.relaxedPinch = true
					break
				}
			} else if n.reachesPinchBoundary(ctx, i) {
				n.continuations++
				n.relaxedPinch = true
				for _, s := range n.pinchSeeds {
					n.dist[s.cell] = n.cost[s.cell]
				}
				n.mouseCells = n.mouseCells[:0]
				n.extended = n.settle(ctx, w, 0, unreachable, n.pinchSeeds)
				break
			}
		}
	}
	n.key.relaxedPinch = n.relaxedPinch
	n.cachedKey, n.cached = n.key, ctx.Err() == nil
}

// Continue the same field: a boundary seed becomes eligible at its strict
// distance, then pays its own entry weight. Feeding seeds in time order keeps
// distant offers out of earlier Dial revolutions. Strict labels stay final.
func (n *FlatNav) settle(ctx context.Context, w *game.World, queued int, limit int32, seeds []pinchSeed) bool {
	stride := n.stride
	offsets := [4]int{-stride, 1, stride, -1}
	dist := n.dist
	for current := int32(1); (queued > 0 || len(seeds) > 0) && current <= limit; current++ {
		if queued == 0 {
			current = seeds[0].distance
		}
		if current&63 == 0 && ctx.Err() != nil {
			return false
		}
		for len(seeds) > 0 && seeds[0].distance == current {
			i := seeds[0].cell
			seeds = seeds[1:]
			if dist[i] > 0 {
				dist[i] = -current - 1
				n.pinchState[i] = pinchReached
				b := (current + n.entryCost(i)) & (bucketCount - 1)
				n.buckets[b] = append(n.buckets[b], int32(i))
				queued++
			}
		}
		b := current & (bucketCount - 1)
		batch := n.buckets[b]
		if len(batch) == 0 {
			continue
		}
		queued -= len(batch)
		n.waveVisits += uint64(len(batch))
		// Most offers go into precisely these two buckets. Accumulate
		// their tails locally instead of writing slice headers per cell.
		floorBucket, fogBucket := (current+floorCost)&(bucketCount-1), (current+fogCost)&(bucketCount-1)
		floor, fog := n.buckets[floorBucket], n.buckets[fogBucket]
		previous := len(floor) + len(fog)
		offer := func(j int, weight int32) {
			if weight&pinchFlag != 0 && !n.relaxedPinch {
				dist[j] = 0
				n.pinchSeeds = append(n.pinchSeeds, pinchSeed{j, current})
				return
			}
			dist[j] = -current - 1
			if n.relaxedPinch {
				n.pinchState[j] = pinchReached
			}
			v := int32(j)
			switch weight {
			case fogCost:
				fog = append(fog, v)
			case floorCost:
				floor = append(floor, v)
			case spawnFlag | floorCost:
				floor = append(floor, ^v)
			default:
				if weight&spawnFlag != 0 {
					v = ^v
				}
				weight &^= spawnFlag | pinchFlag
				dest := (current + weight) & (bucketCount - 1)
				n.buckets[dest] = append(n.buckets[dest], v)
				queued++
			}
		}
		for _, id := range batch {
			i := int(id)
			if i < 0 {
				i = ^i
				group := w.Grid[n.point(i)].SpawnGroup
				for _, step := range offsets {
					j := i + step
					if weight := dist[j]; weight > 0 && n.cellKind[j] == game.Spawn && w.Grid[n.point(j)].SpawnGroup == group {
						offer(j, weight)
					}
				}
				continue
			}
			// Most neighbours have already received an offer. The four
			// direct probes avoid a variable-length loop on every maze cell.
			if j := i - stride; dist[j] > 0 {
				offer(j, dist[j])
			}
			if j := i + 1; dist[j] > 0 {
				offer(j, dist[j])
			}
			if j := i + stride; dist[j] > 0 {
				offer(j, dist[j])
			}
			if j := i - 1; dist[j] > 0 {
				offer(j, dist[j])
			}
		}
		queued += len(floor) + len(fog) - previous
		n.buckets[floorBucket], n.buckets[fogBucket], n.buckets[b] = floor, fog, batch[:0]
		n.settledThrough = max(n.settledThrough, current)
		if len(n.mouseCells) > 0 {
			waiting := n.mouseCells[:0]
			for _, i := range n.mouseCells {
				if i < 0 || dist[i] >= 0 {
					waiting = append(waiting, i)
				}
			}
			n.mouseCells = waiting
			if len(waiting) == 0 {
				limit = current + localRadius*floorCost
			}
		}
	}
	return queued == 0
}
