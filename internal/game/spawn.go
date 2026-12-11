package game

import "slices"

type SpawnState uint8

const (
	SpawnUnknown SpawnState = iota
	SpawnInside
	SpawnOutside
)

// MouseSteps is the same traversal policy for a planner tree and a submitted
// path. Forks keep their own crossed flag; no hypothetical move changes World.
type MouseSteps struct {
	world *World
	state SpawnState
	group int
	start Point
}

func (w *World) StepsFor(m Mouse) MouseSteps {
	state := w.MouseSpawn[m.ID]
	if m.ImmunityTurns > 0 {
		state = SpawnOutside
	}
	s := MouseSteps{world: w, state: state}
	if state == SpawnInside {
		var ok bool
		if s.group, ok = w.MouseSpawnGroup[m.ID]; !ok {
			s.state = SpawnUnknown
			return s
		}
		if s.start, ok = w.MouseSpawnStart[m.ID]; !ok {
			s.start = m.Position
		}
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
		return kind != Wall
	}
	if crossed || s.state == SpawnOutside {
		return false
	}
	if s.state == SpawnInside {
		return s.world.Grid[to].SpawnGroup == s.group
	}
	return s.world.Grid.CanStep(from, to)
}

// Every row and column of a 3x3 room with a single door is contiguous.
// An observed floor between two squares of this group can be used for
// transit even if fog beyond an unobserved wall connects it to the field.
// This evidence never changes the cell's kind.
func (s MouseSteps) RoomGap(p Point) bool {
	if s.state != SpawnInside || p.Dist(s.start) > 4 {
		return false
	}
	own := func(c Cell) bool { return c.Kind == Spawn && c.SpawnGroup == s.group }
	for _, dir := range Directions {
		d := dir.Delta()
		if !own(s.world.Grid[p.Add(d)]) {
			continue
		}
		// The maximum span is three steps, so one endpoint must be adjacent.
		q := p.Sub(d)
		c := s.world.Grid[q]
		if own(c) || c.Kind != Wall && c.Kind != Spawn && own(s.world.Grid[q.Sub(d)]) {
			return true
		}
	}
	return false
}

// A room covers at most a 3x3 square plus its door. Prove a crossing
// locally on observed floor, even when sanitizing without a navigation field.
// Unseen walls at the back of the room cannot be used to prove an exit.
func (s MouseSteps) OutsideAt(p Point) bool {
	return s.state == SpawnInside && s.outsideRoom(p)
}

func (s MouseSteps) outsideRoom(p Point) bool {
	w := s.world
	kind := w.Grid[p].Kind
	if kind == Spawn || kind == Wall {
		return false
	}
	if p.Dist(s.start) > 4 {
		return true
	}
	if s.RoomGap(p) {
		return false
	}
	// The flanks of an observed one-cell doorway distinguish its two
	// sides even if only the first tile beyond the door is visible.
	for i, dir := range Directions {
		d := dir.Delta()
		door := p.Sub(d)
		cell := w.Grid[door]
		if cell.Kind != Spawn || cell.SpawnGroup != s.group {
			continue
		}
		side := Directions[(i+1)%4].Delta()
		if w.Grid[door.Add(side)].Kind == Wall && w.Grid[door.Sub(side)].Kind == Wall {
			start := s.start.Sub(door)
			behind := w.Grid[door.Sub(d)]
			if start[0]*d[0]+start[1]*d[1] < 0 || behind.Kind == Spawn && behind.SpawnGroup == s.group {
				return true
			}
		}
	}
	if kind == Unknown {
		return false
	}
	var cells [10]Point
	cells[0] = p
	count := 1
	for i := 0; i < count; i++ {
		q := cells[i]
		if q.Dist(s.start) > 4 || w.Grid[q].Kind == ExitConfirmed {
			return true
		}
		for _, other := range w.Mice {
			if other.Position == q && (other.ImmunityTurns > 0 || w.MouseSpawn[other.ID] == SpawnOutside) {
				return true
			}
		}
		for _, dir := range Directions {
			next := q.Add(dir.Delta())
			kind := w.Grid[next].Kind
			if kind != Floor && kind != ExitConfirmed && kind != ExitCandidate {
				continue
			}
			if slices.Contains(cells[:count], next) || s.RoomGap(next) {
				continue
			}
			if count == len(cells) {
				return true
			}
			cells[count] = next
			count++
		}
	}
	return false
}
