package rules

import (
	"fmt"
	"slices"

	"datsescape/internal/game"
)

func ValidateAndSanitize(w *game.World, d game.TickDecision) (game.TickDecision, []string) {
	out := game.TickDecision{Command: game.Command{RoundID: w.RoundID, TurnNo: w.TurnNo, Mice: []game.MouseAction{}}, Goals: d.Goals}
	var warnings []string
	if d.RoundID != w.RoundID || d.TurnNo != w.TurnNo {
		return out, []string{"stale decision; waiting"}
	}
	live := make(map[string]game.Mouse, len(w.Mice))
	for _, m := range w.Mice {
		if m.ID != "" && m.HP > 0 {
			live[m.ID] = m
		}
	}
	if d.Recall && len(live) > 0 && len(live) <= 2 {
		out.Recall = true
		return out, nil
	}
	if d.Recall {
		warnings = append(warnings, "recall threshold exceeded")
	}
	actions := make(map[string]game.MouseAction, len(d.Mice))
	for _, a := range d.Mice {
		m, ok := live[a.ID]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: unknown mouse", a.ID))
			continue
		}
		if _, dup := actions[a.ID]; dup {
			warnings = append(warnings, fmt.Sprintf("%s: duplicate command", a.ID))
			continue
		}
		clean, why := sanitize(w, m, a)
		actions[a.ID] = clean
		for _, reason := range why {
			warnings = append(warnings, a.ID+": "+reason)
		}
	}
	// Include mice omitted from the request. A stationary mouse always owns
	// its cell. Shortening can cause a second collision, so resolve to a fixed
	// point; each iteration strictly decreases the total number of steps.
	for {
		owner := make(map[game.Point]string, len(live))
		losers := make(map[string]bool)
		for _, m := range w.Mice {
			if _, alive := live[m.ID]; !alive {
				continue
			}
			a := actions[m.ID]
			p := m.Position
			if n := len(a.Path); n > 0 {
				p = a.Path[n-1]
			}
			old, occupied := owner[p]
			if !occupied {
				owner[p] = m.ID
				continue
			}
			if len(a.Path) < len(actions[old].Path) {
				losers[old] = true
				owner[p] = m.ID
			} else {
				losers[m.ID] = true
			}
		}
		changed := false
		for _, m := range w.Mice {
			a := actions[m.ID]
			if losers[m.ID] && len(a.Path) > 0 {
				a.Path = safeLanding(w, m, a.Path[:len(a.Path)-1])
				actions[m.ID] = a
				changed = true
				warnings = append(warnings, m.ID+": endpoint collision")
			}
		}
		if !changed {
			break
		}
	}
	// A collision or an omitted command can leave a mouse standing on a
	// parked ball. Prefer an unoccupied safe landing if waiting is lethal.
	for _, m := range w.Mice {
		if m.HP <= 0 || m.Speed <= 0 {
			continue
		}
		a := actions[m.ID]
		if len(a.Path) != 0 {
			continue
		}
		hits := w.BallContacts(m.Position, nil)
		if w.BallParking[m.Position] == 0 || m.Equipment.Cap > 0 {
			if game.BallDamage(hits, m.Equipment.Cap) < min(100, m.HP+50*a.Heal) {
				continue
			}
		}
		for _, dir := range game.Directions {
			q := m.Position.Add(dir.Delta())
			if !w.InBounds(q) || !w.Grid.CanStep(m.Position, q) || w.Hazard(q, m.Equipment.Cap) {
				continue
			}
			occupied := slices.ContainsFunc(w.Mice, func(other game.Mouse) bool { return other.HP > 0 && other.Position == q }) ||
				slices.ContainsFunc(w.Enemy, func(other game.EnemyMouse) bool { return other.Position == q })
			if occupied {
				continue
			}
			taken := false
			for _, other := range actions {
				if n := len(other.Path); n > 0 && other.Path[n-1] == q {
					taken = true
					break
				}
			}
			if taken {
				continue
			}
			actions[m.ID] = game.MouseAction{ID: m.ID, Path: []game.Point{q}, Equip: a.Equip}
			warnings = append(warnings, m.ID+": unsafe stationary ball contact")
			break
		}
	}
	for _, m := range w.Mice {
		a := actions[m.ID]
		if len(a.Path) > 0 || a.Heal > 0 || a.Facing != "" || len(a.Equip) > 0 {
			out.Mice = append(out.Mice, a)
		}
	}
	return out, warnings
}
func sanitize(w *game.World, m game.Mouse, a game.MouseAction) (game.MouseAction, []string) {
	clean := game.MouseAction{ID: m.ID}
	var warnings []string
	for _, v := range a.Equip {
		switch v {
		case "boots", "belt", "armor", "cap":
			if !slices.Contains(clean.Equip, v) {
				clean.Equip = append(clean.Equip, v)
			}
		default:
			warnings = append(warnings, "unknown equipment")
		}
	}
	if a.Target != "" || a.Boost || len(a.Path) > 0 && (a.Facing != "" || a.Heal != 0) || a.Heal != 0 && a.Facing != "" {
		return clean, append(warnings, "unsupported or conflicting actions")
	}
	if a.Heal != 0 {
		if a.Heal < 1 || a.Heal > m.Pocket.Cheese {
			return clean, append(warnings, "invalid cheese count")
		}
		clean.Heal = a.Heal
	}
	if a.Facing != "" {
		if a.Facing.Delta() == (game.Point{}) {
			return clean, append(warnings, "unknown facing")
		}
		clean.Facing = a.Facing
	}
	from := m.Position
	for i, p := range a.Path {
		var reason string
		switch {
		case i >= m.Speed:
			reason = "speed exceeded"
		case from.Dist(p) != 1:
			reason = "nonadjacent step"
		case !w.InBounds(p) || !w.Grid.CanStep(from, p):
			reason = "wall or spawn entry"
		case w.StepHazard(p, m.Equipment.Cap) || game.BallDamage(w.BallContacts(m.Position, a.Path[:i+1])-w.BallParking[p], m.Equipment.Cap) > 0:
			reason = "active trap or ball"
		}
		if reason != "" {
			warnings = append(warnings, reason)
			break
		}
		clean.Path = append(clean.Path, p)
		from = p
	}
	land := safeLanding(w, m, clean.Path)
	if len(land) != len(clean.Path) {
		warnings = append(warnings, "unsafe ball landing")
	}
	clean.Path = land
	return clean, warnings
}

func safeLanding(w *game.World, m game.Mouse, path []game.Point) []game.Point {
	for len(path) > 0 && game.BallDamage(w.BallContacts(m.Position, path), m.Equipment.Cap) > 0 {
		path = path[:len(path)-1]
	}
	return path
}
