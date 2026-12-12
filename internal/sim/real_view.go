package sim

import "datsescape/internal/game"

// All teams use one scratch view, consumed before observing the next team.
// Only personal, currently visible targets can be named in a dash. The
// smaller local window retains the whole longest legal dash (16 + target).
const realSight = maxLocalReach + 1

const (
	reserved uint8 = 1 << iota
	hazard
	coinHere
	cheeseHere
	bagHere
)

type realTile struct{ seenBy, flags uint8 }

type realEnemy struct {
	hits, damage int
	game.Mouse
	seenBy uint8
}

type realView struct {
	round      string
	turn, size int
	mice       [7]game.Mouse
	enemy      []realEnemy
	tiles      []realTile
	touched    []point
}

func (v *realView) tile(p point) *realTile { return &v.tiles[p[1]*v.size+p[0]] }

type realField struct {
	realView
	// Packed per-cell lists. A pair of intersecting lanes can show two
	// balls at the same coordinate. Zero means empty in both indices.
	occupant, ballAt, next []int32
	changed                []int
	blocked                []bool
	cast                   []point
	balls                  []ball
}

func (f *realField) indexWorld(e *Engine) {
	if f.tiles == nil {
		n := len(e.board.floor)
		f.size = e.board.size
		f.tiles = make([]realTile, n)
		f.occupant = make([]int32, n)
		f.ballAt = make([]int32, n)
		f.blocked = make([]bool, n)
	}
	f.round, f.turn = e.roundID, e.turn
	for _, i := range f.changed {
		f.occupant[i], f.ballAt[i] = 0, 0
	}
	f.changed = f.changed[:0]
	for i := range e.units {
		u := &e.units[i]
		if u.live {
			j := e.board.index(u.Position)
			f.occupant[j] = int32(i + 1)
			f.changed = append(f.changed, j)
		}
	}
	f.next = f.next[:0]
	for i, b := range e.board.balls {
		j := e.board.index(b.pos)
		f.next = append(f.next, f.ballAt[j])
		f.ballAt[j] = int32(i + 1)
		f.changed = append(f.changed, j)
	}
}

// As in occludeStatic, only an occupant of a statically visible cell
// blocks a ray. The per-origin mask avoids sorting and binary searches.
func (f *realField) sight(e *Engine, m game.Mouse, bit uint8) {
	f.cast = e.castTo(m.Position, m.Facing, false, f.cast[:0], realSight)
	occupied := false
	for _, p := range f.cast {
		i := e.board.index(p)
		if f.occupant[i] != 0 && p != m.Position {
			f.blocked[i] = true
			occupied = true
		}
	}
cells:
	for _, p := range f.cast {
		t := f.tile(p)
		if t.seenBy&bit != 0 {
			continue
		}
		if occupied {
			d := p.Sub(m.Position)
			n := max(d[0], -d[0], d[1], -d[1])
			for i := 1; i < n; i++ {
				q := m.Position.Add(point{floorDiv(2*i*d[0]+n, 2*n), floorDiv(2*i*d[1]+n, 2*n)})
				if f.blocked[e.board.index(q)] {
					continue cells
				}
			}
		}
		if t.seenBy == 0 {
			f.touched = append(f.touched, p)
		}
		t.seenBy |= bit
	}
	if occupied {
		for _, p := range f.cast {
			f.blocked[e.board.index(p)] = false
		}
	}
}

func (f *realField) observe(e *Engine, ti int, r *realRival) {
	for _, p := range f.touched {
		*f.tile(p) = realTile{}
	}
	f.touched, f.enemy, f.balls = f.touched[:0], f.enemy[:0], f.balls[:0]
	f.mice = [7]game.Mouse{}
	for slot, u := range e.roster(ti) {
		if !u.live {
			continue
		}
		f.mice[slot] = u.Mouse
		f.sight(e, u.Mouse, 1<<slot)
	}
	for _, p := range f.touched {
		i := e.board.index(p)
		if !e.board.floor[i] {
			r.remember(p, realWall)
			continue
		}
		if r.at(p) == 0 {
			r.remember(p, realFloor)
		}
		t := f.tile(p)
		if k := f.occupant[i]; k > 0 {
			t.flags |= reserved
			u := &e.units[k-1]
			if u.team != ti {
				f.enemy = append(f.enemy, realEnemy{Mouse: u.Mouse, seenBy: t.seenBy})
			}
		}
		if v, ok := e.board.loose[p]; ok {
			if v.Coins > 0 {
				t.flags |= coinHere
			}
			if v.Cheese > 0 {
				t.flags |= cheeseHere
			}
		}
		if len(e.board.bags[p]) != 0 {
			t.flags |= bagHere
		}
		for k := f.ballAt[i]; k != 0; k = f.next[k-1] {
			if b := e.board.balls[k-1]; e.turn >= b.again {
				f.balls = append(f.balls, b)
			}
		}
	}
	// Project only what the team just saw, stopping at fog. No static
	// trap data, exit distance field or hidden ball forecast is exposed.
	for _, b := range f.balls {
		p, d := b.pos, b.facing.Delta()
		f.tile(p).flags |= hazard
		for range game.BallSpeed {
			if r.at(p.Add(d)) == realWall {
				d = point{}.Sub(d)
			}
			p = p.Add(d)
			if r.at(p) < realFloor {
				break
			}
			t := f.tile(p)
			if t.seenBy == 0 && t.flags == 0 {
				f.touched = append(f.touched, p)
			}
			t.flags |= hazard
		}
	}
	r.update(&f.realView, e.teams[ti].moves)
}

func (v *realView) reserve(p point) {
	t := v.tile(p)
	if t.seenBy == 0 && t.flags == 0 {
		v.touched = append(v.touched, p)
	}
	t.flags |= reserved
}
