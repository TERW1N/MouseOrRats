package game

import "slices"

func (m Mouse) VulnerableToBall() bool {
	return m.HP <= 75 && m.Equipment.Cap == 0
}

func (w *World) BankLanding(m Mouse, p Point) bool {
	return m.Pocket.Coins > 0 && len(w.Confirmed) > 0 && (w.Grid[p].Kind == ExitConfirmed || slices.Contains(w.Confirmed, p))
}

// BallLegs splits a sweep at each change of direction. The turning point
// belongs to the incoming leg. A ball blocked on both sides makes one contact.
func BallLegs(path []Point, visit func([]Point)) {
	if len(path) == 0 {
		return
	}
	start := 0
	var direction Point
	for i := 1; i < len(path); i++ {
		step := path[i].Sub(path[i-1])
		if step == (Point{}) {
			continue
		}
		if direction != (Point{}) && step != direction {
			visit(path[start:i])
			start = i
		}
		direction = step
	}
	visit(path[start:])
}

func BallDamage(hits, cap int) int {
	if cap > 0 && hits > 0 {
		hits--
	}
	return 75 * hits
}

// BallContacts counts a straight passage once, even if both trajectories
// share several cells. A return passage or a different ball has a separate ID.
func (w *World) BallContacts(start Point, path []Point) int {
	if len(path) == 0 {
		return w.BallDangerHard[start]
	}
	var seen [16]int
	passes := seen[:0]
	unmapped := 0
	for i, p := range path {
		if w.BallDangerHard[p] == 0 {
			continue
		}
		for _, id := range w.BallPasses[p] {
			found := false
			for _, prior := range passes {
				if id == prior {
					found = true
					break
				}
			}
			if !found {
				passes = append(passes, id)
			}
		}
		// Also support worlds assembled directly from a cell hazard map.
		unmapped = max(unmapped, w.BallDangerHard[p]-w.BallParking[p]-len(w.BallPasses[p]))
		if i == len(path)-1 {
			unmapped += w.BallParking[p]
		}
	}
	return len(passes) + unmapped
}

func (w *World) StepHazard(p Point, cap int) bool {
	tr, known := w.TrapsKnown[p]
	return BallDamage(w.BallDangerHard[p]-w.BallParking[p], cap) > 0 || known && w.TurnNo >= tr.ActiveAgainTurn
}
