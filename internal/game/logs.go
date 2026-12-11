package game

// EarlyLogs identifies new evidence of damage in this arena, including a
// loss for which the server supplied no move result.
func EarlyLogs(prev, next Snapshot) bool {
	for _, trap := range next.TrapEvents {
		if trap.Type == "hatch" || trap.Type == "teleport" {
			return true
		}
	}
	for _, m := range next.Moves {
		if m.Reason == "trap" || m.Reason == "teleport" {
			return true
		}
	}
	if prev.RoundID != next.RoundID {
		return false
	}
	for _, old := range prev.Mice {
		hp := 0
		for _, m := range next.Mice {
			if old.ID == m.ID {
				hp = m.HP
				break
			}
		}
		if hp < old.HP {
			return true
		}
	}
	return false
}

func MoveNeedsLogs(m MoveResult) bool {
	if m.Action == "recall" {
		return true
	}
	switch m.Reason {
	case "invalid", "trap", "teleport", "dead", "recalled":
		return true
	case "wall", "border", "spawn", "collision":
		return false
	default:
		return !m.Completed && m.Steps < m.Requested
	}
}
