package world

import "datsescape/internal/game"

func (t *Tracker) safe(trail map[game.Point]bool, p game.Point) {
	if _, trap := t.World.TrapsKnown[p]; !trap && !t.World.CautionAt(p) && t.World.InBounds(p) {
		trail[p] = true
	}
}

func (t *Tracker) enemyTrails(prev, s game.Snapshot) {
	w := &t.World
	// A gap is evidence only for the next four commands. Never shorten a
	// newer stop reported by one of our own mice.
	for p, seen := range t.enemyCaution {
		if s.TurnNo > seen+4 {
			if w.TempTrapCaution[p] == seen-1 {
				delete(w.TempTrapCaution, p)
			}
			delete(t.enemyCaution, p)
		}
	}
	for _, e := range s.Enemy {
		path := e.Walked
		if len(path) == 0 || e.HP <= 0 {
			continue
		}
		if p := path[len(path)-1]; p.Dist(e.Position) > 1 {
			_, known := w.TrapsKnown[p]
			if w.InBounds(p) && !known && !w.CautionAt(p) {
				if t.enemyCaution == nil {
					t.enemyCaution = make(map[game.Point]int)
				}
				t.enemyCaution[p] = s.TurnNo
				w.TempTrapCaution[p] = s.TurnNo - 1
				delete(w.EnemySafe, p)
			}
			continue
		}
		valid := true
		if prev.RoundID == s.RoundID {
			for _, old := range prev.Enemy {
				if old.ID == e.ID && old.TeamID == e.TeamID {
					valid = e.HP >= old.HP
					break
				}
			}
		}
		for i := 1; valid && i < len(path); i++ {
			valid = path[i-1].Dist(path[i]) == 1
		}
		if valid {
			for _, p := range path {
				t.safe(t.World.EnemySafe, p)
			}
		}
	}
}
