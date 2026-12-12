// Package sim runs the DatsEscape rules locally, with one independent world per seed.
package sim

import (
	"fmt"
	"math"
	"math/rand/v2"

	"datsescape/internal/game"
)

type point = game.Point

const squad = 5

// Rates are probabilities per eligible floor cell. The peripheral coin/cheese
// rates and ball sightings are estimated from the two test-4 recordings.
type Densities struct{ Hatch, Teleport, Ball, Coin, Cheese, Gear float64 }

func DefaultDensities() Densities { return Densities{0.01, 0.005, 0.0015, 0.002, 0.0035, 0.003} }

type room struct {
	cells     [6]point
	hardCells []point
	hardSlots []point
	door      point
}

// spawnCells intentionally keeps legacy six-cell room storage unchanged.
func (r *room) spawnCells() []point {
	if r.hardCells != nil {
		return r.hardCells
	}
	return r.cells[:]
}

// placementCells differs from the full spawn room only when a sampled formation
// constrains the starting positions.
func (r *room) placementCells() []point {
	if r.hardSlots != nil {
		return r.hardSlots
	}
	return r.spawnCells()
}

type bag struct {
	game.Inventory
	owner     int
	generated bool
}
type ball struct {
	pos    point
	facing game.Dir
	again  int
}

type arena struct {
	live, hard   bool
	seven        bool
	finals       bool
	real         *realMap
	size, radius int
	center       point
	floor        []bool
	group        []int32
	dist         []int32
	rooms        []room
	traps        map[point]game.Trap
	balls        []ball
	loose        map[point]game.Inventory
	bags         map[point][]bag
	supply       [3][]point // rich (finals: inner), other (finals: peripheral), all eligible
}

func newArena(size int) *arena {
	r := size / 2
	return &arena{size: size, radius: r, center: point{r, r}, floor: make([]bool, size*size), group: make([]int32, size*size),
		traps: make(map[point]game.Trap), loose: make(map[point]game.Inventory), bags: make(map[point][]bag)}
}

func stream(seed int64, subsystem uint64) *rand.Rand {
	return rand.New(rand.NewPCG(uint64(seed), subsystem))
}
func sq(p point) int                   { return p[0]*p[0] + p[1]*p[1] }
func (a *arena) index(p point) int     { return p[1]*a.size + p[0] }
func (a *arena) pos(i int) point       { return point{i % a.size, i / a.size} }
func (a *arena) inSquare(p point) bool { return uint(p[0]) < uint(a.size) && uint(p[1]) < uint(a.size) }
func (a *arena) inside(p point) bool {
	return a.inSquare(p) && sq(p.Sub(a.center)) <= a.radius*a.radius
}
func (a *arena) open(p point) bool   { return a.inSquare(p) && a.floor[a.index(p)] }
func (a *arena) spawn(p point) int32 { return a.group[a.index(p)] }
func (a *arena) obstacle(from, to point) string {
	if !a.inside(to) {
		return "border"
	}
	if !a.open(to) {
		return "wall"
	}
	if g := a.spawn(to); g != 0 && g != a.spawn(from) {
		return "spawn"
	}
	return ""
}
func (a *arena) exit(p point) bool {
	d := p.Sub(a.center)
	return max(d[0], -d[0], d[1], -d[1]) <= game.ExitSize/2
}
func (a *arena) carve(p point) {
	if a.inside(p) {
		a.floor[a.index(p)] = true
	}
}

// Each edge of a randomized spanning tree forms a 2–4 cell passage.
// Extra edges introduce loops while retaining blind branches.
func (a *arena) maze(rng *rand.Rand) {
	stride := 4
	if a.live {
		stride = 8
	}
	seen := make([]bool, len(a.floor))
	stack := []point{a.center}
	seen[a.index(a.center)] = true
	limit := (a.radius - 13) * (a.radius - 13)
	link := func(p point, d point) {
		width := 2 + rng.IntN(3)
		for step := 0; step <= stride; step++ {
			for k := 0; k < width; k++ {
				offset := k - (width-1)/2
				a.carve(point{p[0] + d[0]*step - d[1]*offset, p[1] + d[1]*step + d[0]*offset})
			}
		}
	}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		var dirs [4]point
		n := 0
		for _, dir := range game.Directions {
			d := dir.Delta()
			q := point{p[0] + stride*d[0], p[1] + stride*d[1]}
			if sq(q.Sub(a.center)) <= limit && !seen[a.index(q)] {
				dirs[n] = d
				n++
			}
		}
		if n == 0 {
			stack = stack[:len(stack)-1]
			continue
		}
		d := dirs[rng.IntN(n)]
		q := point{p[0] + stride*d[0], p[1] + stride*d[1]}
		link(p, d)
		seen[a.index(q)] = true
		stack = append(stack, q)
	}
	for i, ok := range seen {
		if !ok {
			continue
		}
		p := a.pos(i)
		for _, d := range []point{{1, 0}, {0, 1}} {
			q := point{p[0] + stride*d[0], p[1] + stride*d[1]}
			probe, odds := 3, 5
			if a.live {
				probe, odds = stride/2, 3
			}
			if a.inSquare(q) && seen[a.index(q)] && !a.open(point{p[0] + probe*d[0], p[1] + probe*d[1]}) && rng.IntN(odds) == 0 {
				link(p, d)
			}
		}
	}
	if a.live {
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				a.carve(a.center.Add(point{dx, dy}))
			}
		}
		return
	}
	// Continuous annuli and radial passages connect the two ring corridors.
	for i := range a.floor {
		p := a.pos(i)
		radius := math.Sqrt(float64(sq(p.Sub(a.center))))
		if math.Abs(radius-float64(a.radius-14)) <= 1.7 || math.Abs(radius-float64(a.radius)/2) <= 1.7 || a.exit(p) {
			a.floor[i] = true
		}
	}
	for i := range 12 {
		angle := float64(i) * math.Pi / 6
		for r := a.radius / 2; r <= a.radius-14; r++ {
			p := a.center.Add(point{int(math.Round(float64(r) * math.Cos(angle))), int(math.Round(float64(r) * math.Sin(angle)))})
			a.carve(p)
			a.carve(p.Add(point{0, 1}))
			a.carve(p.Add(point{1, 0}))
		}
	}
}

func (a *arena) makeRooms(teams int, offset float64, o *Overlay) error {
	wanted := max(4, 2*teams)
	// Leave space for the sealed perimeter of each room, including diagonal sites.
	sites := int(2 * math.Pi * float64(a.radius-5) / 10)
	if sites < wanted {
		return fmt.Errorf("diameter %d has room for fewer than %d spawn rooms", a.size, wanted)
	}
	chosen := make([]bool, sites)
	for pass := 0; pass < 2; pass++ {
		count := wanted
		if pass == 1 {
			count = sites
		}
		for n := range count {
			idx := n * sites / count
			if chosen[idx] {
				continue
			}
			chosen[idx] = true
			angle := offset + 2*math.Pi*float64(idx)/float64(sites)
			c, s := math.Cos(angle), math.Sin(angle)
			mid := a.center.Add(point{int(math.Round(float64(a.radius-5) * c)), int(math.Round(float64(a.radius-5) * s))})
			in := point{}
			if math.Abs(c) > math.Abs(s) {
				in[0] = -int(math.Copysign(1, c))
			} else {
				in[1] = -int(math.Copysign(1, s))
			}
			side := point{-in[1], in[0]}
			at := func(depth, lane int) point {
				return point{mid[0] + depth*in[0] + lane*side[0], mid[1] + depth*in[1] + lane*side[1]}
			}
			blocked := false
			for d := -2; d <= 1; d++ {
				for k := -2; k <= 2; k++ {
					p := at(d, k)
					if !a.inside(p) || o.known(p) {
						blocked = true
					}
				}
			}
			for d := 1; sq(at(d, 0).Sub(a.center)) > (a.radius-15)*(a.radius-15); d++ {
				p := at(d, 0)
				if o.known(p) && !o.cells[p].open {
					blocked = true
				}
			}
			if blocked || o.nearHazard(mid, at) {
				continue
			}
			var rm room
			for d := -2; d <= 1; d++ {
				for k := -2; k <= 2; k++ {
					p := at(d, k)
					isRoom := d >= -1 && d <= 0 && k >= -1 && k <= 1
					a.floor[a.index(p)] = isRoom
					if isRoom {
						rm.cells[(d+1)*3+k+1] = p
						a.group[a.index(p)] = int32(len(a.rooms) + 1)
					}
				}
			}
			rm.door = at(1, 0)
			for d := 1; ; d++ {
				p := at(d, 0)
				if !a.inside(p) {
					return fmt.Errorf("no maze connection from room at %v", mid)
				}
				if sq(p.Sub(a.center)) <= (a.radius-15)*(a.radius-15) && (!a.live || a.open(p)) {
					break
				}
				a.carve(p)
			}
			a.rooms = append(a.rooms, rm)
			if len(a.rooms) == wanted {
				return nil
			}
		}
	}
	return fmt.Errorf("observations leave space for only %d of %d spawn rooms", len(a.rooms), wanted)
}

// Reverse BFS respects the one-way doors. dist is immutable for the round.
func (a *arena) distances() {
	a.dist = make([]int32, len(a.floor))
	for i := range a.dist {
		a.dist[i] = -1
	}
	q := make([]int, 0, len(a.floor)/3)
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			i := a.index(a.center.Add(point{dx, dy}))
			a.dist[i] = 0
			q = append(q, i)
		}
	}
	for head := 0; head < len(q); head++ {
		i := q[head]
		p := a.pos(i)
		for _, dir := range game.Directions {
			v := p.Add(dir.Delta())
			if !a.open(v) {
				continue
			}
			j := a.index(v)
			if a.dist[j] < 0 && (a.group[i] == 0 || a.group[j] == a.group[i]) {
				a.dist[j] = a.dist[i] + 1
				q = append(q, j)
			}
		}
	}
}

func generate(size, teams int, seed int64, rates Densities, o *Overlay) (*arena, error) {
	return generateProfile(size, teams, seed, rates, o, "default")
}

// Observed peripheral loose loot per eligible floor, not known server spawn
// probabilities. The same relative weights apply to initial and replacement
// loot, including when a caller overrides the base (inner) densities.
const (
	finalsCoinWeight   = .00072 / .005
	finalsCheeseWeight = .00150 / .0065
)

// In finals, conservatively exclude generated hatches at Euclidean distance
// <15 from *any* cell of a synthetic room. Keep exactly 15 eligible. This is
// a simulator margin, not evidence of immunity to teleports or rolling balls.
func (a *arena) protectedFloor() []bool {
	if a.hard && !a.finals {
		return nil
	}
	limit := 19 * 19 // legacy profiles exclude every generated hazard through 19
	if a.finals {
		limit = 15*15 - 1
	}
	protected := make([]bool, len(a.floor))
	for _, rm := range a.rooms {
		for _, p := range rm.spawnCells() {
			for y := -19; y <= 19; y++ {
				for x := -19; x <= 19; x++ {
					q := p.Add(point{x, y})
					if x*x+y*y <= limit && a.inSquare(q) {
						protected[a.index(q)] = true
					}
				}
			}
		}
	}
	return protected
}

func generateProfile(size, teams int, seed int64, rates Densities, o *Overlay, profile string) (*arena, error) {
	a := newArena(size)
	a.seven = IsSquad7(profile)
	a.finals = IsFinals(profile)
	a.hard = profile == "live-hard" || a.finals
	a.live = profile == "live" || a.hard
	geom := stream(seed, 1)
	var roomErr error
	if profile == ProfileFinalsReal {
		a.real = new(realMap)
		a.realMaze(geom)
		roomErr = a.makeRealRooms(teams, geom.Float64()*2*math.Pi, o)
	} else if a.hard {
		a.hardMaze(geom)
		roomErr = a.makeHardRooms(teams, geom.Float64()*2*math.Pi, geom.IntN(hardRoomShapes), o)
	} else {
		a.maze(geom)
		roomErr = a.makeRooms(teams, geom.Float64()*2*math.Pi, o)
	}
	if roomErr != nil {
		return nil, roomErr
	}
	if err := o.applyGeometry(a); err != nil {
		return nil, err
	}
	if o != nil {
		if a.real != nil {
			inner, outer := realRings(a.radius)
			for _, p := range o.order {
				d := sq(p.Sub(a.center))
				for _, hi := range [2]int{inner, outer} {
					if d >= (hi-5)*(hi-5) && d <= hi*hi && !a.open(p) {
						return nil, fmt.Errorf("observed wall %v conflicts with continuous track at radius %d", p, hi)
					}
				}
			}
		}
		if err := o.connectRooms(a); err != nil {
			return nil, err
		}
	}
	a.distances()
	for _, rm := range a.rooms {
		if a.seven && len(rm.placementCells()) < 7 {
			return nil, fmt.Errorf("spawn at %v cannot fit seven mice", rm.door)
		}
		if a.dist[a.index(rm.door)] < 0 {
			return nil, fmt.Errorf("spawn at %v disconnected from exit", rm.door)
		}
	}
	if a.real != nil {
		if err := a.realItems(seed, rates, o); err != nil {
			return nil, err
		}
		return a, nil
	}
	protected := a.protectedFloor()
	tr, br, lr := stream(seed, 2), stream(seed, 3), stream(seed, 4)
	for i, dist := range a.dist {
		p := a.pos(i)
		if dist < 0 || a.group[i] != 0 || a.exit(p) {
			continue
		}
		r2 := float64(sq(p.Sub(a.center))) / float64(a.radius*a.radius)
		band := 1
		coinRate, cheeseRate := rates.Coin, rates.Cheese
		if a.finals {
			if r2 > .75*.75 {
				coinRate *= finalsCoinWeight
				cheeseRate *= finalsCheeseWeight
			} else {
				band = 0
			}
		} else if r2 >= 0.15*0.15 && r2 <= 0.75*0.75 {
			band = 0
			if !a.hard {
				coinRate *= 24
				cheeseRate *= 24
			}
		}
		a.supply[band] = append(a.supply[band], p)
		a.supply[2] = append(a.supply[2], p)
		if a.hard || !protected[i] {
			v := tr.Float64()
			switch {
			case v < rates.Hatch:
				if !a.finals || !protected[i] {
					a.traps[p] = game.Trap{Type: "hatch"}
				}
			case v < rates.Hatch+rates.Teleport:
				a.traps[p] = game.Trap{Type: "teleport"}
			}
			if br.Float64() < rates.Ball {
				a.balls = append(a.balls, ball{p, game.Directions[br.IntN(4)], 0})
			}
		}
		var loot game.Inventory
		if lr.Float64() < coinRate {
			loot.Coins = 1
		}
		if lr.Float64() < cheeseRate {
			loot.Cheese = 1
		}
		if loot != (game.Inventory{}) {
			a.loose[p] = loot
		}
		if lr.Float64() < rates.Gear {
			a.bags[p] = []bag{gearBag(lr)}
		}
	}
	o.applyItems(a, lr)
	return a, nil
}

func gearBag(r *rand.Rand) bag {
	b := bag{owner: -1, generated: true}
	slots := [4]*int{&b.Boots, &b.Belt, &b.Armor, &b.Cap}
	*slots[r.IntN(len(slots))] = 1
	return b
}
