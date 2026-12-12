package game

type SpawnState uint8

const (
	SpawnUnknown SpawnState = iota
	SpawnInside
	SpawnOutside
)

// MouseSteps is the same traversal policy for a planner tree and a submitted
// path. Forks keep their own crossed flag; no hypothetical move changes World.
type MouseSteps struct {
	world    *World
	state    SpawnState
	group    int
	start    Point
	exterior map[Point]bool // Evidence shared by branches of this traversal.
}

func (w *World) StepsFor(m Mouse) MouseSteps {
	state := w.MouseSpawn[m.ID]
	if m.ImmunityTurns > 0 {
		state = SpawnOutside
	}
	s := MouseSteps{world: w, state: state}
	if state == SpawnOutside {
		s.group = w.MouseSpawnGroup[m.ID]
		s.start = w.MouseSpawnStart[m.ID]
	}
	if state == SpawnInside {
		var ok bool
		if s.group, ok = w.MouseSpawnGroup[m.ID]; !ok {
			s.state = SpawnUnknown
			return s
		}
		if s.start, ok = w.MouseSpawnStart[m.ID]; !ok {
			s.start = m.Position
		}
		s.exterior = make(map[Point]bool)
	}
	return s
}

func (w *World) CanMouseStep(m Mouse, from, to Point) bool {
	s := w.StepsFor(m)
	return s.CanStep(from, to, from != m.Position && s.OutsideAt(from))
}

func (s MouseSteps) CanStep(from, to Point, crossed bool) bool {
	return s.world.InBounds(to) && s.CanEnter(from, to, s.world.Grid[to].Kind, crossed)
}

// CanEnter accepts an in-bounds tile from either Grid or its indexed view.
func (s MouseSteps) CanEnter(from, to Point, kind CellKind, crossed bool) bool {
	if kind != Spawn {
		if kind == Wall {
			return false
		}
		if crossed || s.state == SpawnOutside && s.group != 0 && s.nearRoom(to) {
			if s.RoomGap(to) {
				return false
			}
			if kind == Floor {
				for dir, face := range Directions {
					if to.Add(face.Delta()) == from && s.outwardDoor(to, dir) {
						return false
					}
				}
			}
		}
		return true
	}
	if crossed || s.state == SpawnOutside {
		return false
	}
	if s.state == SpawnInside {
		return s.world.Grid[to].SpawnGroup == s.group
	}
	return s.world.Grid.CanStep(from, to)
}

// A wide room can have unmarked floor between sparse spawn observations.
const roomGapLimit = 6
const roomSearchRadius = 12

func (s MouseSteps) own(p Point) bool {
	c := s.world.Grid[p]
	return c.Kind == Spawn && c.SpawnGroup == s.group
}

// Find the first same-group marker along a clear row or column.
func (s MouseSteps) markerDistance(p, step Point, limit int) int {
	for i := 1; i <= limit; i++ {
		p = p.Add(step)
		c := s.world.Grid[p]
		switch c.Kind {
		case Wall:
			return 0
		case Spawn:
			if c.SpawnGroup == s.group {
				return i
			}
			return 0
		}
	}
	return 0
}

func (s MouseSteps) RoomGap(p Point) bool {
	if s.state != SpawnInside && (s.state != SpawnOutside || s.group == 0) {
		return false
	}
	if k := s.world.Grid[p].Kind; k == Wall || k == Spawn {
		return false
	}
	for _, axis := range [...]Point{{1, 0}, {0, 1}} {
		dist := s.markerDistance(p, axis, roomGapLimit-1)
		if dist > 0 && s.markerDistance(p, Point{}.Sub(axis), roomGapLimit-dist) > 0 {
			return !s.beyondDoor(p)
		}
	}
	return false
}

// A flanked doorway has a known room side. Unmarked door tiles also
// separate the interior and exterior floor components during the flood.
func (s MouseSteps) outwardDoor(door Point, dir int) bool {
	if facing, ok := s.world.SpawnDoors[door]; ok {
		return Directions[dir] == facing
	}
	d, side := Directions[dir].Delta(), Directions[(dir+1)%4].Delta()
	g := s.world.Grid
	if g[door.Add(side)].Kind != Wall || g[door.Sub(side)].Kind != Wall {
		return false
	}
	// In the middle of a narrow room another marker ahead still bounds
	// an interior gap. An observed opening beyond the flanks takes priority.
	ahead := door.Add(d)
	widens := g[ahead.Add(side)].Kind == Floor || g[ahead.Sub(side)].Kind == Floor
	if !widens && s.markerDistance(door, d, roomGapLimit-1) > 0 {
		return false
	}
	if s.own(door) {
		// A mouse can be born in the doorway. Cut the flanked tile out
		// of the observed floor and find room markers on each side.
		inside := s.roomSide(door, Point{}.Sub(d))
		return inside && !s.roomSide(door, d)
	}
	inside := door.Sub(d)
	return g[door].Kind == Floor && s.own(inside) && !s.outwardDoor(inside, dir)
}

func (s MouseSteps) roomSide(door, axis Point) bool {
	const radius = roomGapLimit
	var queue [(2*radius + 1) * (2*radius + 1)]Point
	var seen [2*radius + 1][2*radius + 1]bool
	queue[0] = axis
	seen[axis[0]+radius][axis[1]+radius] = true
	for head, tail := 0, 1; head < tail; head++ {
		off := queue[head]
		p := door.Add(off)
		if s.own(p) {
			return true
		}
		if s.world.Grid[p].Kind != Floor {
			continue
		}
		for _, dir := range Directions {
			q := off.Add(dir.Delta())
			x, y := q[0]+radius, q[1]+radius
			if uint(x) > 2*radius || uint(y) > 2*radius || q[0]*axis[0]+q[1]*axis[1] <= 0 || seen[x][y] {
				continue
			}
			seen[x][y] = true
			queue[tail] = q
			tail++
		}
	}
	return false
}

func (s MouseSteps) beyondDoor(p Point) bool {
	for i, dir := range Directions {
		if s.outwardDoor(p.Sub(dir.Delta()), i) {
			return true
		}
	}
	return false
}

func (s MouseSteps) outsideWitness(p Point) bool {
	w := s.world
	if w.Grid[p].Kind == ExitConfirmed || s.beyondDoor(p) {
		return true
	}
	for _, other := range w.Mice {
		if other.Position == p && (other.ImmunityTurns > 0 || w.MouseSpawn[other.ID] == SpawnOutside) {
			return true
		}
	}
	// A visible wall between the birth cell and this collinear floor
	// cell separates the two. An uninterrupted run of floor proves nothing.
	delta := p.Sub(s.start)
	if delta != (Point{}) && (delta[0] == 0 || delta[1] == 0) {
		step := Point{max(-1, min(1, delta[0])), max(-1, min(1, delta[1]))}
		for q := s.start.Add(step); q != p; q = q.Add(step) {
			if w.Grid[q].Kind == Wall {
				return true
			}
		}
	}
	return false
}

func (s MouseSteps) OutsideAt(p Point) bool {
	return s.state == SpawnInside && s.outsideRoom(p)
}

func (s MouseSteps) nearRoom(p Point) bool {
	d := p.Sub(s.start)
	return max(d[0], -d[0], d[1], -d[1]) <= roomSearchRadius
}

func (s MouseSteps) outsideRoom(p Point) bool {
	if outside, ok := s.exterior[p]; ok {
		return outside
	}
	kind := s.world.Grid[p].Kind
	if kind == Spawn || kind == Wall || s.RoomGap(p) {
		return false
	}
	if kind == Unknown {
		// Only a directly observed doorway can certify a step into fog.
		return s.beyondDoor(p)
	}
	// Only observed floor connects two points. Cache the component so
	// other branches can reuse a witness without repeating the flood.
	cells := []Point{p}
	s.exterior[p] = false
	outside := false
	for i := 0; i < len(cells) && !outside; i++ {
		q := cells[i]
		if s.outsideWitness(q) {
			outside = true
			break
		}
		for dir, facing := range Directions {
			next := q.Add(facing.Delta())
			k := s.world.Grid[next].Kind
			if k != Floor && k != ExitConfirmed && k != ExitCandidate ||
				s.outwardDoor(q, dir) || s.outwardDoor(next, (dir+2)%4) {
				continue
			}
			if known, ok := s.exterior[next]; ok {
				if known {
					outside = true
					break
				}
				continue
			}
			if !s.RoomGap(next) {
				s.exterior[next] = false
				cells = append(cells, next)
			}
		}
	}
	if outside {
		for _, q := range cells {
			s.exterior[q] = true
		}
	}
	return outside
}
