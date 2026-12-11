package world

import "datsescape/internal/game"

func (t *Tracker) safe(trail map[game.Point]bool, p game.Point) {
	if _, trap := t.World.TrapsKnown[p]; !trap && t.World.InBounds(p) {
		trail[p] = true
	}
}

func (t *Tracker) enemyTrails(prev, s game.Snapshot) {
	for _, e := range s.Enemy {
		path := e.Walked
		if len(path) == 0 || path[len(path)-1] != e.Position || e.HP <= 0 {
			continue
		}
		valid := true
		if prev.RoundID == s.RoundID && prev.TurnNo+1 == s.TurnNo {
			for _, old := range prev.Enemy {
				if old.ID == e.ID && old.TeamID == e.TeamID {
					valid = e.HP >= old.HP && old.Position.Dist(path[0]) <= 1
					break
				}
			}
		}
		for i := 1; valid && i < len(path); i++ {
			valid = path[i-1].Dist(path[i]) <= 1
		}
		if valid {
			for _, p := range path {
				t.safe(t.World.EnemySafe, p)
			}
		}
	}
}
