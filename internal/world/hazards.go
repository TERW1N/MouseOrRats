package world

import (
	"slices"

	"datsescape/internal/game"
)

func (t *Tracker) updateHazards(dt int) {
	w := &t.World
	for p, n := range w.TempTrapCaution {
		if w.TurnNo > n+12 {
			delete(w.TempTrapCaution, p)
		}
	}
	for _, e := range w.TrapEvents {
		if e.Type == "hatch" || e.Type == "teleport" {
			p := e.Position
			if e.Type == "teleport" {
				key := mouseTurn{e.MouseID, w.TurnNo - 1}
				if entry, ok := t.teleportEntries[key]; ok {
					p = entry
				}
			}
			rememberTrap(w, p, e.Type, w.TurnNo-1)
		}
	}
	trackBalls(w, dt)
	ProjectDashes(w)
}

const ballMemory = 32
const patrolMemory = 32
const fogMemory = 2

type ballPose struct {
	p   game.Point
	dir game.Dir
}

func opposite(d game.Dir) game.Dir {
	switch d {
	case game.Up:
		return game.Down
	case game.Down:
		return game.Up
	case game.Left:
		return game.Right
	case game.Right:
		return game.Left
	}
	return d
}

func rollStep(w *game.World, b ballPose, extraWall *game.Point) ballPose {
	blocked := func(p game.Point) bool {
		return !w.InBounds(p) || w.Grid[p].Kind == game.Wall || extraWall != nil && p == *extraWall
	}
	q := b.p.Add(b.dir.Delta())
	if blocked(q) {
		b.dir = opposite(b.dir)
		q = b.p.Add(b.dir.Delta())
		if blocked(q) {
			q = b.p
		}
	}
	return ballPose{q, b.dir}
}

type flight struct {
	path   [game.BallSpeed + 1]game.Point
	end    ballPose
	fogAt  int // len(path) when the entire sweep is known.
	alt    [game.BallSpeed + 1]game.Point
	altEnd ballPose
}

// At the first unknown cell the two hypotheses are open floor or a wall.
// Both trajectories spend exactly the same number of substeps, including bounces.
func projectBall(w *game.World, b ballPose) flight {
	f := flight{fogAt: game.BallSpeed + 1}
	f.path[0] = b.p
	for i := 1; i < len(f.path); i++ {
		next := rollStep(w, b, nil)
		if f.fogAt == len(f.path) && w.Grid[next.p].Kind == game.Unknown {
			f.fogAt = i
			alt := b
			for j := i; j < len(f.alt); j++ {
				alt = rollStep(w, alt, &next.p)
				f.alt[j] = alt.p
			}
			f.altEnd = alt
		}
		f.path[i], b = next.p, next
	}
	f.end = b
	return f
}

// Only a direct observation proves a lane. Track association, inferred poses
// and paths after the first unknown step are deliberately excluded.
func (t *Tracker) observeBallPaths() {
	w := &t.World
	for _, tr := range w.Traps {
		if tr.Type != "ball" || tr.Facing.Delta() == (game.Point{}) || w.Grid[tr.Position].Kind != game.Floor {
			continue
		}
		f := projectBall(w, ballPose{tr.Position, tr.Facing})
		if w.BallTrapFree == nil {
			w.BallTrapFree = make(map[game.Point]bool)
		}
		for _, p := range f.path[:f.fogAt] {
			if w.Grid[p].Kind == game.Floor {
				t.safe(w.BallTrapFree, p)
			}
		}
	}
	// Some older snapshots also include visible fixed traps.
	for _, tr := range w.Traps {
		if tr.Type == "hatch" || tr.Type == "teleport" {
			delete(w.BallTrapFree, tr.Position)
		}
	}
}

func advanceBall(w *game.World, b *game.TrackedBall, dt int) {
	for turn := w.TurnNo - dt; turn < w.TurnNo && b.TTL > 0; turn++ {
		b.TTL--
		// A ball observed disarmed stayed still during that one observed turn.
		if !b.Active && turn == b.LastSeenTurn {
			continue
		}
		f := projectBall(w, ballPose{b.Position, b.Facing})
		b.Position, b.Facing = f.end.p, f.end.dir
		if b.AltTTL > 0 {
			alt := projectBall(w, ballPose{b.AltPos, b.AltFacing})
			b.AltPos, b.AltFacing = alt.end.p, alt.end.dir
			b.AltTTL--
			if alt.fogAt < len(alt.path) {
				b.TTL = min(b.TTL, fogMemory)
			}
		} else if f.fogAt < len(f.path) {
			b.AltPos, b.AltFacing, b.AltTTL = f.altEnd.p, f.altEnd.dir, min(b.TTL, fogMemory)
		}
		if f.fogAt < len(f.path) {
			b.TTL = min(b.TTL, fogMemory)
		}
	}
}

func observedBall(trap game.VisibleTrap, turn int) game.TrackedBall {
	return game.TrackedBall{Position: trap.Position, Facing: trap.Facing, Active: trap.Active, LastSeenTurn: turn, TTL: ballMemory}
}

func trackBalls(w *game.World, dt int) {
	var visible []game.VisibleTrap
	for _, tr := range w.Traps {
		if tr.Type == "ball" {
			visible = append(visible, tr)
		}
	}
	tracks := w.TrackedBalls
	for i := range tracks {
		advanceBall(w, &tracks[i], dt)
	}
	tracks = slices.DeleteFunc(tracks, func(b game.TrackedBall) bool { return b.TTL == 0 })
	used := make([]bool, len(visible))
	// Visit all exact matches before distance one, then two. LastSeenTurn and
	// used consume both sides of a match, even for two co-located observations.
	for distance := 0; distance <= 2; distance++ {
		for i, tr := range visible {
			if used[i] {
				continue
			}
			for j, b := range tracks {
				if b.LastSeenTurn == w.TurnNo {
					continue
				}
				d := b.Position.Dist(tr.Position)
				if b.AltTTL > 0 {
					d = min(d, b.AltPos.Dist(tr.Position))
				}
				if d == distance {
					tracks[j] = observedBall(tr, w.TurnNo)
					f := projectBall(w, ballPose{tr.Position, tr.Facing})
					if b.AltTTL == 0 && f.fogAt == len(f.path) {
						tracks[j].TTL = patrolMemory
					}
					used[i] = true
					break
				}
			}
		}
	}
	for i, tr := range visible {
		if !used[i] {
			tracks = append(tracks, observedBall(tr, w.TurnNo))
		}
	}

	contradicted := func(p game.Point) bool {
		if w.Grid[p].LastSeenTurn != w.TurnNo || !slices.Contains(w.Cells, p) {
			return false
		}
		return !slices.ContainsFunc(visible, func(v game.VisibleTrap) bool { return v.Position.Dist(p) <= 1 })
	}
	w.TrackedBalls = tracks[:0]
	w.BallDangerHard = make(map[game.Point]int)
	w.BallDangerSoft = make(map[game.Point]bool)
	w.NextBallSweep = nil
	w.BallPasses = make(map[game.Point][]int)
	w.BallParking = make(map[game.Point]int)
	pass := 0
	for _, b := range tracks {
		seen := b.LastSeenTurn == w.TurnNo
		if !seen {
			if b.AltTTL > 0 && contradicted(b.AltPos) {
				b.AltTTL = 0
			}
			if contradicted(b.Position) {
				if b.AltTTL == 0 {
					continue
				}
				b.Position, b.Facing, b.TTL, b.AltTTL = b.AltPos, b.AltFacing, min(b.TTL, b.AltTTL), 0
			}
		}
		w.TrackedBalls = append(w.TrackedBalls, b)
		f := projectBall(w, ballPose{b.Position, b.Facing})
		hardEnd := 0
		if seen && b.Active {
			hardEnd = f.fogAt
			if f.fogAt == len(f.path) {
				next := projectBall(w, f.end)
				if w.NextBallSweep == nil {
					w.NextBallSweep = make(map[game.Point]bool)
				}
				for _, p := range next.path[:next.fogAt] {
					w.NextBallSweep[p] = true
				}
			}
		} else if seen {
			w.BallParking[b.Position]++
			w.BallDangerHard[b.Position]++
		}
		game.BallLegs(f.path[:hardEnd], func(leg []game.Point) {
			pass++
			for i, p := range leg {
				if i == 0 || p != leg[i-1] {
					w.BallDangerHard[p]++
					w.BallPasses[p] = append(w.BallPasses[p], pass)
				}
			}
		})
		for _, p := range f.path[hardEnd:] {
			w.BallDangerSoft[p] = true
		}
		for _, p := range f.alt[f.fogAt:] {
			w.BallDangerSoft[p] = true
		}
		if b.AltTTL > 0 {
			alt := projectBall(w, ballPose{b.AltPos, b.AltFacing})
			for _, p := range alt.path {
				w.BallDangerSoft[p] = true
			}
		}
	}
}

// ProjectDashes counts each reachable strike once per attacker and target.
func ProjectDashes(w *game.World) {
	const radius = 16 // 8 base + 2 boots + 3 dash + 3 cheese.
	const width = 2*radius + 1
	// Reuse the projection after warm-up. A planner's shallow copy with
	// no DashHits must first get its own maps, even if DashDanger was set.
	if w.DashHits == nil || w.DashDanger == nil {
		w.DashDanger = make(map[game.Point]bool)
		w.DashHits = make(map[game.Point][4]int)
		w.DashNextSoft = nil
	} else {
		clear(w.DashDanger)
		clear(w.DashHits)
		clear(w.DashNextSoft)
	}
	var offsets [4]game.Point
	for i, dir := range game.Directions {
		offsets[i] = dir.Delta()
	}
	for _, enemy := range w.Enemy {
		if enemy.DashCooldown != 0 && enemy.DashCooldown != 1 {
			continue
		}
		d := enemy.Facing.Delta()
		if d == (game.Point{}) {
			continue
		}
		speed := enemy.Speed // Effective walking speed already includes boots.
		if speed <= 0 {
			speed = 8
			if enemy.Equipment.Boots > 0 {
				speed += 2
			}
		}
		reach := speed + 3
		if enemy.Pocket.Cheese > 0 {
			reach += 3
		}
		// The strike cell is one step ahead of the attacker's unchanged
		// facing. Only targets in its original forward half-plane are visible.
		direction := 0
		for game.Directions[direction] != enemy.Facing {
			direction++
		}
		// All 545 possible landings fit in a 33x33 square.
		// Keep one queue across layers and avoid hashing its four neighbours.
		// Retain sparse overflow storage for nonstandard speeds.
		var visited [width]uint64
		visited[radius] = 1 << radius
		var beyond map[game.Point]bool
		var cells [1 + 2*radius*(radius+1)]game.Point
		queue := append(cells[:0], enemy.Position)
		movement := w.StepsFor(enemy.Mouse)
		for depth, head := 0, 0; depth <= reach && head < len(queue); depth++ {
			end := len(queue)
			for ; head < end; head++ {
				p := queue[head]
				hit := p.Add(d)
				rel := hit.Sub(enemy.Position)
				if rel[0]*d[0]+rel[1]*d[1] >= 0 && movement.CanStep(p, hit, false) {
					if enemy.DashCooldown == 1 {
						if w.DashNextSoft == nil {
							w.DashNextSoft = make(map[game.Point]bool)
						}
						w.DashNextSoft[hit] = true
					} else {
						w.DashDanger[hit] = true
						hits := w.DashHits[hit]
						hits[direction]++
						w.DashHits[hit] = hits
					}
				}
				if depth == reach {
					continue
				}
				for _, off := range offsets {
					q := p.Add(off)
					x, y := q[0]-enemy.Position[0]+radius, q[1]-enemy.Position[1]+radius
					if uint(x) < width && uint(y) < width {
						bit := uint64(1) << uint(x)
						if visited[y]&bit != 0 || !movement.CanStep(p, q, false) {
							continue
						}
						visited[y] |= bit
					} else {
						if beyond[q] || !movement.CanStep(p, q, false) {
							continue
						}
						if beyond == nil {
							beyond = make(map[game.Point]bool)
						}
						beyond[q] = true
					}
					queue = append(queue, q)
				}
			}
		}
	}
}

func rememberTrap(w *game.World, p game.Point, kind string, firedTurn int) {
	// The arena for N+1 reports the last turn's events. A trap that fired
	// on N becomes active again at the beginning of N+5.
	delete(w.BallTrapFree, p)
	delete(w.OwnSafe, p)
	delete(w.EnemySafe, p)
	if n, ok := w.TempTrapCaution[p]; ok && n <= firedTurn {
		delete(w.TempTrapCaution, p)
	}
	again := firedTurn + 5
	if firedTurn < 0 {
		again = 0 // The rolling log predates the continuous arena window.
	}
	if old, ok := w.TrapsKnown[p]; !ok || again > old.ActiveAgainTurn {
		if !ok || old.Type != kind {
			w.MarkNavDirty(p)
		}
		w.TrapsKnown[p] = game.Trap{Type: kind, ActiveAgainTurn: again}
	}
}

// Generic trap stops are ambiguous until a log identifies the cause.
func (t *Tracker) observeMoveTrap(m game.MoveResult, path []game.Point) {
	w := &t.World
	if m.Reason == "trap" && m.Position != nil {
		p, n := *m.Position, w.TurnNo-1
		t.trapStops[mouseTurn{m.MouseID, n}] = p
		w.TempTrapCaution[p] = n
		delete(w.BallTrapFree, p)
		delete(w.OwnSafe, p)
		delete(w.EnemySafe, p)
	}
	if m.Reason != "teleport" || m.Steps <= 0 || m.Steps > len(path) {
		return
	}
	p := path[m.Steps-1]
	t.teleportEntries[mouseTurn{m.MouseID, w.TurnNo - 1}] = p
	w.TempTrapCaution[p] = w.TurnNo - 1
	delete(w.BallTrapFree, p)
	delete(w.OwnSafe, p)
	delete(w.EnemySafe, p)
}
