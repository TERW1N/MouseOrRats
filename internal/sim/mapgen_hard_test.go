package sim

import (
	"math"
	"testing"

	"datsescape/internal/game"
)

func TestHardMapGeometry(t *testing.T) {
	for seed := int64(42); seed <= 45; seed++ {
		a, err := generateProfile(823, 70, seed, Densities{Hatch: .013, Teleport: .005, Ball: .0015, Coin: .005, Cheese: .0065, Gear: .003}, nil, "live-hard")
		if err != nil {
			t.Fatal(seed, err)
		}
		var floor, total, narrow, intN, unreachable, farRoutes int
		var ratio float64
		for i, open := range a.floor {
			p := a.pos(i)
			if !a.inside(p) {
				continue
			}
			total++
			if !open {
				continue
			}
			floor++
			if a.dist[i] < 0 {
				unreachable++
			}
			r := math.Sqrt(float64(sq(p.Sub(a.center))))
			if r < float64(a.radius-25) {
				w := false
				for x := -1; x <= 0; x++ {
					for y := -1; y <= 0; y++ {
						tl := p.Add(point{x, y})
						if a.open(tl) && a.open(tl.Add(point{0, 1})) && a.open(tl.Add(point{1, 0})) && a.open(tl.Add(point{1, 1})) {
							w = true
						}
					}
				}
				if !w {
					narrow++
				}
				if r >= 50 {
					intN++
					// The BFS ends at the nearest exit tile, not at its center.
					d := p.Sub(a.center)
					eucl := math.Hypot(float64(max(0, absHard(d[0])-2)), float64(max(0, absHard(d[1])-2)))
					ratio += float64(a.dist[i]) / eucl
					if float64(a.dist[i]) >= eucl+100 {
						farRoutes++
					}
				}
			}
		}
		density := float64(floor) / float64(total)
		t.Logf("seed=%d floor=%.4f narrow=%d unreachable=%d mean center exit stretch=%.4f far=%d rooms=%d", seed, density, narrow, unreachable, ratio/float64(intN), farRoutes, len(a.rooms))
		if narrow != 0 || unreachable != 0 || density < .69 || density > .72 {
			t.Errorf("seed %d: invalid geometry", seed)
		}
		if ratio/float64(intN) < 1.5 || ratio/float64(intN) > 1.8 || farRoutes == 0 {
			t.Errorf("seed %d: invalid route stretch", seed)
		}

		for _, p := range hardArticulations(a) {
			if sq(p.Sub(a.center)) < (a.radius-25)*(a.radius-25) {
				t.Errorf("seed %d: one-cell interior bottleneck at %v", seed, p)
			}
		}
		centralRun, globalRun, ends := hardAxialRuns(a)
		t.Logf("seed=%d longest straight center exit span=%d, endpoints=%v, map-wide max=%d", seed, centralRun, ends, globalRun)
		// A whole exit-crossing run should fit roughly inside one
		// 72-cell macro block. Isolated longer straight corridors remain
		// possible away from the exit (for example at a clipped rim).
		if centralRun > 80 || globalRun > 240 {
			t.Errorf("seed %d: uninterrupted axial span is too long: central=%d, any=%d", seed, centralRun, globalRun)
		}
		var axisWalls [4]point
		for j, dir := range game.Directions {
			p := a.center
			for a.open(p) {
				p = p.Add(dir.Delta())
			}
			axisWalls[j] = p
			if absHard(p[0]-a.center[0])+absHard(p[1]-a.center[1]) > 40 {
				t.Errorf("seed %d: physical wall too far from exit along %v: %v", seed, dir, p)
			}
		}
		t.Logf("seed=%d first walls on four cardinal rays from exit center=%v", seed, axisWalls)
		macro, minDepth, maxDepth := hardPeninsulas(a)
		t.Logf("seed=%d single-door peninsulas of 72-cell blocks=%d max-depth range=%d–%d", seed, macro, minDepth, maxDepth)
		if macro < 2 {
			t.Errorf("seed %d has fewer than two fully attached peninsulas with calibrated return distance", seed)
		}

		eligible := float64(len(a.supply[2]))
		hatch, teleport, cheese, coin := 0, 0, 0, 0
		for _, tr := range a.traps {
			switch tr.Type {
			case "hatch":
				hatch++
			case "teleport":
				teleport++
			}
		}
		for _, item := range a.loose {
			cheese += item.Cheese
			coin += item.Coins
		}
		t.Logf("seed=%d densities hatch/teleport/cheese/coin/gear/ball %.5f/%.5f/%.5f/%.5f/%.5f/%.5f", seed, float64(hatch)/eligible, float64(teleport)/eligible, float64(cheese)/eligible, float64(coin)/eligible, float64(len(a.bags))/eligible, float64(len(a.balls))/eligible)
		for i, sample := range [][2]float64{{float64(hatch), .013}, {float64(teleport), .005}, {float64(cheese), .0065}, {float64(coin), .005}, {float64(len(a.bags)), .003}, {float64(len(a.balls)), .0015}} {
			n, p := sample[0], sample[1]
			if math.Abs(n-eligible*p) > 5*math.Sqrt(eligible*p*(1-p)) {
				t.Errorf("seed %d density %d not compatible with %.4f", seed, i, p)
			}
		}

		var shapes [hardRoomShapes]int
		for i, r := range a.rooms {
			mn, mx := r.hardCells[0], r.hardCells[0]
			doors := 0
			for _, p := range r.spawnCells() {
				for j := range p {
					mn[j] = min(mn[j], p[j])
					mx[j] = max(mx[j], p[j])
				}
				if a.spawn(p) != int32(i+1) || a.dist[a.index(p)] <= 0 {
					t.Fatalf("bad room %d cell %v", i, p)
				}
				for _, dir := range game.Directions {
					q := p.Add(dir.Delta())
					if a.open(q) && a.spawn(q) == 0 {
						doors++
						if q != r.door || a.obstacle(q, p) != "spawn" {
							t.Fatalf("illegal room neighbor %v -> %v", p, q)
						}
					}
				}
			}
			if doors != 1 {
				t.Fatalf("room %d has %d exits", i, doors)
			}
			w, h := mx[0]-mn[0]+1, mx[1]-mn[1]+1
			if len(r.hardCells) != w*h {
				t.Fatal("nonrectangular spawn body")
			}
			switch {
			case w == 3 && h == 3:
				shapes[hardRoomSquare]++
			case min(w, h) == 1 && max(w, h) == 5:
				shapes[hardRoomFive]++
			case min(w, h) == 1 && max(w, h) == 9:
				shapes[hardRoomNine]++
			case min(w, h) == 2 && max(w, h) == 9:
				shapes[hardRoomStaggered]++
			default:
				t.Fatalf("bad spawn dimensions %d x %d", w, h)
			}
		}
		for i, n := range shapes {
			if n == 0 {
				t.Errorf("missing spawn shape %d", i)
			}
		}
	}
}

// Scan carved cells rather than the generator's intended branch metadata:
// a full macro-block with only one doorway must still have exactly one
// connection after fallback repair and spawn placement.
func hardPeninsulas(a *arena) (count, minimum, maximum int) {
	side := hardBlock * hardStride
	for by := a.center[1] - (a.radius/side+1)*side; by < a.size; by += side {
		for bx := a.center[0] - (a.radius/side+1)*side; bx < a.size; bx += side {
			lo, hi := point{bx + hardStride, by + hardStride}, point{bx + side - 1, by + side - 1}
			zone := func(p point) bool { return p[0] >= lo[0] && p[0] <= hi[0] && p[1] >= lo[1] && p[1] <= hi[1] }
			if !a.inside(lo) || !a.inside(hi) || !a.inside(point{lo[0], hi[1]}) || !a.inside(point{hi[0], lo[1]}) {
				continue
			}
			var door []point
			floor := 0
			for y := lo[1]; y <= hi[1]; y++ {
				for x := lo[0]; x <= hi[0]; x++ {
					p := point{x, y}
					if !a.open(p) {
						continue
					}
					floor++
					for _, d := range game.Directions {
						q := p.Add(d.Delta())
						if !zone(q) && a.open(q) {
							door = append(door, p)
						}
					}
				}
			}
			if len(door) < 2 || len(door) > 3 || floor < 2400 {
				continue
			}
			visited := map[point]bool{}
			type visit struct {
				p point
				d int
			}
			var queue []visit
			for _, p := range door {
				if !visited[p] {
					queue = append(queue, visit{p, 1})
					visited[p] = true
				}
			}
			maxDepth := 0
			for i := 0; i < len(queue); i++ {
				p := queue[i]
				maxDepth = max(maxDepth, p.d)
				for _, d := range game.Directions {
					q := p.p.Add(d.Delta())
					if zone(q) && a.open(q) && !visited[q] {
						visited[q] = true
						queue = append(queue, visit{q, p.d + 1})
					}
				}
			}
			if len(queue) == floor && maxDepth >= 80 && maxDepth <= 140 {
				count++
				if count == 1 {
					minimum = maxDepth
				}
				minimum = min(minimum, maxDepth)
				maximum = max(maximum, maxDepth)
			}
		}
	}
	return
}

func TestHardMapCompactRooms(t *testing.T) {
	for seed := int64(42); seed <= 45; seed++ {
		a, err := generateProfile(51, 6, seed, Densities{}, nil, "live-hard")
		if err != nil {
			t.Fatal(seed, err)
		}
		if len(a.rooms) < 7 {
			t.Errorf("seed %d needs six rooms and a spare, got %d", seed, len(a.rooms))
		}
	}
}

// Local 2×2 coverage alone would miss two 2-wide regions joined by one
// edge cell. Independently look for articulation points on the actual floor.
func hardArticulations(a *arena) (choke []point) {
	times, low := make([]int, len(a.floor)), make([]int, len(a.floor))
	clock := 0
	var dfs func(point, int)
	dfs = func(p point, parent int) {
		pi := a.index(p)
		clock++
		times[pi], low[pi] = clock, clock
		children := 0
		chokes := false
		for _, delta := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			q := p.Add(delta)
			if !a.open(q) {
				continue
			}
			qi := a.index(q)
			if qi == parent {
				continue
			}
			if times[qi] == 0 {
				children++
				dfs(q, pi)
				low[pi] = min(low[pi], low[qi])
				if times[pi] <= low[qi] {
					chokes = true
				}
			} else {
				low[pi] = min(low[pi], times[qi])
			}
		}
		if parent >= 0 && chokes || parent < 0 && children > 1 {
			choke = append(choke, p)
		}
	}
	dfs(a.center, -1)
	return
}

// Scan true floor, not the backbone plan. The center span is the longest
// straight row/column of floor intersecting any of the 25 exit cells.
func hardAxialRuns(a *arena) (center, overall int, endpoints [2]point) {
	for axis := range 2 {
		for row := range a.size {
			start := -1
			for col := 0; col <= a.size; col++ {
				p := point{col, row}
				if axis == 1 {
					p = point{row, col}
				}
				if a.open(p) {
					if start < 0 {
						start = col
					}
					continue
				}
				if start < 0 {
					continue
				}
				length := col - start
				overall = max(overall, length)
				if absHard(row-a.radius) <= 2 && start <= a.radius+2 && col-1 >= a.radius-2 && length > center {
					center = length
					endpoints = [2]point{{start, row}, {col - 1, row}}
					if axis == 1 {
						endpoints = [2]point{{row, start}, {row, col - 1}}
					}
				}
				start = -1
			}
		}
	}
	return
}
