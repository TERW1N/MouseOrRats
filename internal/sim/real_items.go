package sim

import (
	"fmt"
	"math/rand/v2"

	"datsescape/internal/game"
)

// Rates are priors, not server constants. R1 saw 43/23 distinct hatches/
// teleports on 4235 walked belt tiles and 10/10 on 2966 rim tiles. No hits
// were on the track itself. Only R2 and the deeper 18558/60 sample the core.
var realDensities = Densities{Hatch: .011, Teleport: .0055, Ball: .0044, Coin: .0044, Cheese: .0078, Gear: .004}

const (
	realCore = iota
	realRich
	realBelt
	realRim
)

// The extra split at .75R concerns loot only. First sightings in a busy
// round are depleted. Use the same weights on placement and replacement.
var realLootWeights = [3][4]float64{
	{1, 1, .15, .15}, // coins
	{1, 1, .19, .19}, // cheese
	{1, 1, .52, .23}, // equipment bags
}

type realMap struct {
	supply [4][]point
}

func realBand(r2, radius int) int {
	switch {
	case 4*r2 < radius*radius:
		return realCore
	case r2 >= max(0, radius-40)*max(0, radius-40):
		return realRim
	case 16*r2 <= 9*radius*radius:
		return realRich
	default:
		return realBelt
	}
}

func (m *realMap) replacement(kind int, rng *rand.Rand) []point {
	var total float64
	for band, cells := range m.supply {
		total += float64(len(cells)) * realLootWeights[kind][band]
	}
	v := rng.Float64() * total
	for band, cells := range m.supply {
		v -= float64(len(cells)) * realLootWeights[kind][band]
		if v < 0 {
			return cells
		}
	}
	return nil
}

func (a *arena) realItems(seed int64, rates Densities, o *Overlay) error {
	loot, balls, traps := stream(seed, 4), stream(seed, 3), stream(seed, 2)
	for i, d := range a.dist {
		if d < 0 || a.group[i] != 0 {
			continue
		}
		p := a.pos(i)
		if a.exit(p) {
			continue
		}
		b := realBand(sq(p.Sub(a.center)), a.radius)
		a.real.supply[b] = append(a.real.supply[b], p)
		var v game.Inventory
		if loot.Float64() < rates.Coin*realLootWeights[0][b] {
			v.Coins = 1
		}
		if loot.Float64() < rates.Cheese*realLootWeights[1][b] {
			v.Cheese = 1
		}
		if v != (game.Inventory{}) {
			a.loose[p] = v
		}
		if loot.Float64() < rates.Gear*realLootWeights[2][b] {
			a.bags[p] = []bag{gearBag(loot)}
		}
	}
	if rates.Ball > 0 {
		a.realBalls(rates.Ball, balls, o)
	}
	o.applyItems(a, loot)

	// Overlay balls may have a different phase or direction. Derive the
	// exclusion mask from the final roster, to both walls, not six steps.
	_, outer := realRings(a.radius)
	limit := (outer - 5) * (outer - 5)
	for p := range a.traps {
		if sq(p.Sub(a.center)) >= limit {
			return fmt.Errorf("observed trap %v conflicts with the clean outer track", p)
		}
	}
	clearLane := make([]bool, len(a.floor))
	for _, b := range a.balls {
		d := b.facing.Delta()
		if d == (point{}) {
			return fmt.Errorf("invalid ball direction at %v", b.pos)
		}
		for _, step := range [2]point{d, point{}.Sub(d)} {
			for p := b.pos; a.open(p); p = p.Add(step) {
				if sq(p.Sub(a.center)) >= limit {
					return fmt.Errorf("observed ball lane at %v crosses the clean outer track", p)
				}
				if _, recorded := a.traps[p]; recorded {
					return fmt.Errorf("recorded static trap on observed ball lane at %v", p)
				}
				clearLane[a.index(p)] = true
			}
		}
	}
	for b, cells := range a.real.supply {
		// Normalize for the unavailable lanes: changing ball density
		// should not silently change the measured trap rate of the maze.
		eligible := func(p point) bool {
			return sq(p.Sub(a.center)) < limit && !clearLane[a.index(p)]
		}
		h, t := rates.Hatch, rates.Teleport
		switch b {
		case realCore:
			h *= 1.15
			t *= 1.15
		case realRim:
			h *= .31
			t *= .42
		}
		count := 0
		for _, p := range cells {
			if eligible(p) {
				count++
			}
		}
		if count == 0 {
			continue
		}
		scale := float64(len(cells)) / float64(count)
		if (h+t)*scale > 1 {
			scale = 1 / (h + t)
		}
		for _, p := range cells {
			if !eligible(p) || o != nil && o.traps[p] != "" {
				continue
			}
			x := traps.Float64()
			switch {
			case x < h*scale:
				a.traps[p] = game.Trap{Type: "hatch"}
			case x < (h+t)*scale:
				a.traps[p] = game.Trap{Type: "teleport"}
			}
		}
	}
	return nil
}

// A two-cell transverse slice is not a rolling-ball corridor. Fully
// observed paths in R1/R2 were at least ten cells long. Enumerating runs
// visits each floor cell twice and allows at most one ball per line.
func (a *arena) realBalls(rate float64, rng *rand.Rand, o *Overlay) {
	type run struct {
		start, d point
		n        int
	}
	var choices [4][]run
	_, outer := realRings(a.radius)
	for _, pool := range a.real.supply {
		for _, p := range pool {
			for _, d := range [2]point{{1, 0}, {0, 1}} {
				if a.open(p.Sub(d)) {
					continue
				}
				n := 0
				for q := p; a.open(q); q = q.Add(d) {
					if sq(q.Sub(a.center)) >= (outer-5)*(outer-5) || a.exit(q) || a.spawn(q) != 0 || o != nil && o.traps[q] != "" {
						n = 0
						break
					}
					n++
				}
				if n >= 10 {
					mid := p.Add(point{d[0] * (n / 2), d[1] * (n / 2)})
					b := realBand(sq(mid.Sub(a.center)), a.radius)
					choices[b] = append(choices[b], run{p, d, n})
				}
			}
		}
	}
	for b, lines := range choices {
		mass := rate * float64(len(a.real.supply[b]))
		if b == realRim {
			mass *= .16
		}
		if b == realCore {
			mass *= 1.12
		}
		n := min(len(lines), int(mass+rng.Float64()))
		for i := range n {
			j := i + rng.IntN(len(lines)-i)
			lines[i], lines[j] = lines[j], lines[i]
			v := lines[i]
			k := rng.IntN(v.n)
			p := v.start.Add(point{v.d[0] * k, v.d[1] * k})
			if rng.IntN(2) == 0 {
				v.d = point{}.Sub(v.d)
			}
			a.balls = append(a.balls, ball{pos: p, facing: direction(v.d)})
		}
	}
}
