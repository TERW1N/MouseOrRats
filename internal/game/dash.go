package game

import "slices"

// TravelPath excludes the strike marker. A point-blank dash has no travel.
func (a MouseAction) TravelPath() []Point {
	if a.Target != "" && len(a.Path) > 0 {
		n := len(a.Path) - 1
		return a.Path[:n:n]
	}
	return a.Path
}

func (a MouseAction) Landing(start Point) Point {
	if path := a.TravelPath(); len(path) > 0 {
		return path[len(path)-1]
	}
	return start
}

// DashReach counts steps to the stop. Speed already includes boots.
func (m Mouse) DashReach(boost bool) int {
	if boost {
		return m.Speed + 6
	}
	return m.Speed + 3
}

// CanTarget takes an enemy from this snapshot. Only the attacking mouse's
// own view counts. The wire format supplies our roster, but no own team ID.
func (w *World) CanTarget(m Mouse, e EnemyMouse) bool {
	return m.HP > 0 && m.Speed > 0 && m.DashCooldown == 0 &&
		m.Facing.Delta() != (Point{}) && w.MouseSpawn[m.ID] != SpawnInside && w.Grid[m.Position].Kind != Spawn &&
		e.ID != "" && e.ID != m.ID && e.HP > 0 && e.ImmunityTurns == 0 && slices.Contains(e.SeenBy, m.ID) &&
		!slices.ContainsFunc(w.Mice, func(ally Mouse) bool { return ally.ID == e.ID })
}

// Dashes resolve before walks. Even an ally planning to walk away can
// still occupy its starting cell when a dash arrives.
func (w *World) DashStopFree(m Mouse, stop Point) bool {
	for _, ally := range w.Mice {
		if ally.ID != m.ID && ally.HP > 0 && ally.Position == stop {
			return false
		}
	}
	for _, e := range w.Enemy {
		if e.HP > 0 && e.Position == stop {
			return false
		}
	}
	return true
}

// A hatch interrupts a dash even when a cap absorbs the damage.
func (w *World) DashCellSafe(m Mouse, p Point) bool {
	_, trap := w.TrapsKnown[p]
	return !trap && w.BallDangerHard[p] == 0 && !(m.VulnerableToBall() && w.BallDangerSoft[p]) &&
		!w.CautionAt(p)
}
