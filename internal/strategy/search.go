package strategy

import "datsescape/internal/game"

// Relative coordinates keep each mouse's entire 25-step neighbourhood compact.
const localWidth = 2*localRadius + 3
const localSize = localWidth * localWidth
const localStart = localSize / 2

func (n *FlatNav) mouseStep(s game.MouseSteps, from, to game.Point, id int, crossed bool) bool {
	return n.passable(id) && s.CanEnter(from, to, n.cellKind[id], crossed)
}

type localSearch struct {
	strictRelay            bool
	center                 game.Point
	sharedSoft             map[game.Point]bool
	localDist, localParent [localSize]int32
	firstDir, softSteps    [localSize]uint8
	crossed                [localSize]bool
	stamp                  [localSize]uint32
	trailCost              [localSize]float64
	localGen               uint32
	order                  [localSize]int32
	count                  int
}

func (s *localSearch) slot(p game.Point) int {
	d := p.Sub(s.center)
	if d[0] < -localRadius || d[0] > localRadius || d[1] < -localRadius || d[1] > localRadius {
		return -1
	}
	return localStart + d[1]*localWidth + d[0]
}

func (s *localSearch) steps(p game.Point) int {
	if s == nil || s.localGen == 0 {
		return -1
	}
	i := s.slot(p)
	if i < 0 || s.stamp[i] != s.localGen {
		return -1
	}
	return int(s.localDist[i])
}

func (s *localSearch) point(i int) game.Point {
	return s.center.Add(game.Point{i%localWidth - localWidth/2, i/localWidth - localWidth/2})
}

func (s *localSearch) path(p game.Point, speed int) []game.Point {
	i := s.slot(p)
	length := s.steps(p)
	if length < 1 {
		return nil
	}
	for length > speed {
		i = int(s.localParent[i])
		length--
	}
	path := make([]game.Point, length)
	for j := length - 1; j >= 0; j-- {
		path[j] = s.point(i)
		i = int(s.localParent[i])
	}
	return path
}

// Fog may be an endpoint of the tree, never an interior vertex. Reservations
// belong to endpoints of commands and do not constrain the search tree.
func (s *localSearch) build(n *FlatNav, m game.Mouse, limit int, fog, avoidSoft bool, entryPenalty ...int) {
	s.buildTree(n, m, limit, fog, avoidSoft, false, entryPenalty...)
}

// A dash uses the same bounded BFS, with strict hazards over its entire
// reach (including the steps beyond walking speed).
func (s *localSearch) buildTree(n *FlatNav, m game.Mouse, limit int, fog, avoidSoft, dash bool, entryPenalty ...int) {
	s.buildFiltered(n, m, limit, fog, avoidSoft, dash, nil, entryPenalty...)
}

// A non-nil prefix map restricts this one tree to verified allied footsteps.
// Reservations remain landing-only, even through a narrow occupied passage.
func (s *localSearch) buildFiltered(n *FlatNav, m game.Mouse, limit int, fog, avoidSoft, dash bool, onlyOwnSafe map[game.Point]bool, entryPenalty ...int) {
	s.center, s.count = m.Position, 1
	s.localGen++
	if s.localGen == 0 {
		clear(s.stamp[:])
		s.localGen = 1
	}
	s.order[0], s.stamp[localStart], s.localDist[localStart] = localStart, s.localGen, 0
	offset := [4]int{-localWidth, 1, localWidth, -1}
	stride := [4]int{-n.stride, 1, n.stride, -1}
	w := n.world
	movement := w.StepsFor(m)
	s.crossed[localStart] = false
	weighSoft := !avoidSoft && m.Equipment.Cap == 0 && len(w.BallDangerSoft) > 0
	s.softSteps[localStart], s.trailCost[localStart] = 0, 0
	penalty := 0
	if len(entryPenalty) > 0 {
		penalty = entryPenalty[0]
	}
	hazards := len(s.sharedSoft) > 0 || len(w.TempTrapCaution) > 0 || len(w.TrapsKnown) > 0 || len(w.BallDangerHard) > 0 || m.Equipment.Cap == 0 && avoidSoft && len(w.BallDangerSoft) > 0
	limit = min(localRadius, limit)
	for k := 0; k < s.count; k++ {
		i := int(s.order[k])
		steps := int(s.localDist[i]) + 1
		if steps > limit {
			break
		}
		p := s.point(i)
		from := n.index(p)
		if from < 0 || i != localStart && n.cellKind[from] == game.Unknown {
			continue
		}
		for dir, delta := range offset {
			j, to := i+delta, from+stride[dir]
			seen := s.stamp[j] == s.localGen
			if seen && ((!weighSoft && penalty == 0) || int(s.localDist[j]) != steps) {
				continue
			}
			q := s.point(j)
			if !n.mouseStep(movement, p, q, to, s.crossed[i]) || !fog && n.cellKind[to] == game.Unknown {
				continue
			}
			if onlyOwnSafe != nil {
				if _, known := w.TrapsKnown[q]; known || !w.OwnSafe[q] && !onlyOwnSafe[q] || w.BallDangerHard[q] > 0 || w.BallDangerSoft[q] {
					continue
				}
			}
			if s.strictRelay && relayObstacle(w, q) {
				continue
			}
			if dash {
				if !w.DashCellSafe(m, q) {
					continue
				}
			} else if hazards {
				// A way around a sweep must clear it along the whole detour.
				// Otherwise each replanning step can turn back toward the same
				// blocked corridor as soon as the ball is beyond one move.
				if w.CautionDanger(m, q) || avoidSoft && w.CautionAt(q) || m.Equipment.Cap == 0 && m.HP <= 75 && s.sharedSoft[q] {
					continue
				}
				if game.BallDamage(w.BallDangerHard[q]-w.BallParking[q], m.Equipment.Cap) > 0 ||
					steps <= m.Speed && avoidSoft && m.Equipment.Cap == 0 && w.BallDangerSoft[q] {
					continue
				}
				speed := max(1, m.Speed)
				// A full-speed prefix ends here. Even in a longer local route
				// it has to survive the next turn's stationary-trap phase.
				if tr, known := w.TrapsKnown[q]; known && w.TurnNo+steps/speed >= tr.ActiveAgainTurn {
					continue
				}
			}
			risk := s.softSteps[i]
			if weighSoft && steps <= m.Speed && w.BallDangerSoft[q] {
				risk++
			}
			trail := s.trailCost[i] + trailEntry(w, q, n.cellKind[to], penalty)
			if seen && (risk > s.softSteps[j] || risk == s.softSteps[j] && trail >= s.trailCost[j]) {
				continue
			}
			s.softSteps[j], s.trailCost[j] = risk, trail
			s.crossed[j] = s.crossed[i] || movement.OutsideAt(q)
			s.localParent[j], s.localDist[j], s.stamp[j] = int32(i), int32(steps), s.localGen
			s.firstDir[j] = s.firstDir[i]
			if i == localStart {
				s.firstDir[j] = uint8(dir)
			}
			if seen {
				continue
			} // All parents of this BFS layer are processed before its children.
			s.order[s.count] = int32(j)
			s.count++
		}
	}
}
