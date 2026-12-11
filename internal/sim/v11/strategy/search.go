package strategy

import (
	"datsescape/internal/game"
	"datsescape/internal/sim/v11"
)

// Relative coordinates keep each mouse's entire 25-step neighbourhood compact.
const localWidth = 2*localRadius + 3
const localSize = localWidth * localWidth
const localStart = localSize / 2

type localSearch struct {
	center                 game.Point
	localDist, localParent [localSize]int32
	firstDir, softSteps    [localSize]uint8
	stamp                  [localSize]uint32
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
func (s *localSearch) build(n *FlatNav, m game.Mouse, limit int, fog, avoidSoft bool) {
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
	weighSoft := !avoidSoft && m.Equipment.Cap == 0 && len(w.BallDangerSoft) > 0
	s.softSteps[localStart] = 0
	hazards := len(w.TrapsKnown) > 0 || m.Equipment.Cap == 0 && (len(w.BallDangerHard) > 0 || avoidSoft && len(w.BallDangerSoft) > 0)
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
			if seen && (!weighSoft || int(s.localDist[j]) != steps || s.softSteps[i] >= s.softSteps[j]) {
				continue
			}
			if !n.canStep(from, to) || !fog && n.cellKind[to] == game.Unknown {
				continue
			}
			if hazards {
				q := s.point(j)
				if v11.Hazard(w, q, m.Equipment.Cap) || avoidSoft && m.Equipment.Cap == 0 && w.BallDangerSoft[q] {
					continue
				}
			}
			if weighSoft {
				risk := s.softSteps[i]
				if w.BallDangerSoft[s.point(j)] {
					risk++
				}
				if seen && risk >= s.softSteps[j] {
					continue
				}
				s.softSteps[j] = risk
			}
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
