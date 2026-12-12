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
			p := a.Landing(m.Position)
			old, occupied := owner[p]
			if !occupied {
				owner[p] = m.ID
				continue
			}
			if len(a.TravelPath()) < len(actions[old].TravelPath()) {
				losers[old] = true
				owner[p] = m.ID
			} else {
				losers[m.ID] = true
			}
		}
		changed := false
		for _, m := range w.Mice {
			a := actions[m.ID]
			if path := a.TravelPath(); losers[m.ID] && len(path) > 0 {
				// A shortened dash cannot strike. Revalidate as a walk,
				// including the smaller speed limit and the new landing.
				if a.Target != "" {
					a = dashFallback(w, m, a, path[:len(path)-1])
				} else {
					a.Path = safeLanding(w, m, path[:len(path)-1])
				}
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
		a := actions[m.ID]
		if m.HP <= 0 || m.Speed <= 0 || len(a.Path) > 0 {
			continue
		}
		hit := game.BallDamage(w.BallContacts(m.Position, nil), m.Equipment.Cap)
		if !w.UnsafeStop(m.Position) && !w.CautionDanger(m, m.Position) && (hit == 0 || a.Heal > 0 && hit < min(100, m.HP+50*a.Heal)) {
			continue
		}
		avoid := m.VulnerableToBall() && len(w.BallDangerSoft) > 0
		path := emergencyPath(w, m, actions, avoid)
		if avoid && len(path) == 0 {
			path = emergencyPath(w, m, actions, false)
		}
		if len(path) > 0 {
			actions[m.ID] = game.MouseAction{ID: m.ID, Path: path, Equip: a.Equip}
			warnings = append(warnings, m.ID+": unsafe stationary landing")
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
	if a.Target != "" || a.Boost {
		if validDash(w, m, a) {
			clean.Target, clean.Boost, clean.Path = a.Target, a.Boost, slices.Clone(a.Path)
			return clean, warnings
		}
		return dashFallback(w, m, clean, a.TravelPath()), append(warnings, "invalid dash")
	}
	if len(a.Path) > 0 && (a.Facing != "" || a.Heal != 0) || a.Heal != 0 && a.Facing != "" {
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
	movement := w.StepsFor(m)
	from, crossed := m.Position, false
	for i, p := range a.Path {
		var reason string
		switch {
		case i >= m.Speed:
			reason = "speed exceeded"
		case from.Dist(p) != 1:
			reason = "nonadjacent step"
		case !movement.CanStep(from, p, crossed):
			reason = "wall or spawn entry"
		case w.CautionDanger(m, p) || w.StepHazard(p, m.Equipment.Cap) || game.BallDamage(w.BallContacts(m.Position, a.Path[:i+1])-w.BallParking[p], m.Equipment.Cap) > 0:
			reason = "active trap or ball"
		}
		if reason != "" {
			warnings = append(warnings, reason)
			break
		}
		clean.Path = append(clean.Path, p)
		from, crossed = p, crossed || movement.OutsideAt(p)
	}
	land := safeLanding(w, m, clean.Path)
	if len(land) != len(clean.Path) {
		warnings = append(warnings, "unsafe landing")
	}
	clean.Path = land
	return clean, warnings
}

func safeLanding(w *game.World, m game.Mouse, path []game.Point) []game.Point {
	// Recheck the actual landing after hard hazards or a collision shorten
	// a banking command. Never turn an escape into a hold on a threat.
	trimmed := false
	for len(path) > 0 {
		end := path[len(path)-1]
		if w.CautionDanger(m, end) || w.UnsafeStop(end) || game.BallDamage(w.BallContacts(m.Position, path), m.Equipment.Cap) > 0 ||
			trimmed && (w.DashDanger[end] || w.DashHits[end] != ([4]int{})) {
			path = path[:len(path)-1]
			continue
		}
		start := m.Position
		if trimmed || !m.VulnerableToBall() || len(w.BallDangerSoft) == 0 || w.BankLanding(m, end) ||
			w.Hazard(start, 0) || w.UnsafeStop(start) || w.CautionDanger(m, start) || w.BallDangerSoft[start] || w.DashDanger[start] || w.DashHits[start] != ([4]int{}) {
			break
		}
		i := slices.IndexFunc(path, func(q game.Point) bool { return w.BallDangerSoft[q] })
		if i < 0 {
			break
		}
		path, trimmed = path[:i], true
	}
	return path
}

// Only used after ordinary paths and endpoint collisions have been resolved.
// Cross a cooling hatch when possible. Keep a survivable N+5 hatch landing
// in reserve until every reachable safe stop has been considered.
func emergencyPath(w *game.World, m game.Mouse, actions map[string]game.MouseAction, avoidSoft bool) []game.Point {
	occupied := make(map[game.Point]bool)
	for _, other := range w.Mice {
		if other.ID == m.ID || other.HP <= 0 {
			continue
		}
		occupied[actions[other.ID].Landing(other.Position)] = true
	}
	for _, enemy := range w.Enemy {
		occupied[enemy.Position] = true
	}
	type node struct {
		p       game.Point
		path    []game.Point
		crossed bool
	}
	movement := w.StepsFor(m)
	seen := map[game.Point]bool{m.Position: true}
	queue := []node{{p: m.Position}}
	var forced []game.Point
	for i := 0; i < len(queue); i++ {
		from := queue[i]
		if len(from.path) >= m.Speed {
			continue
		}
		for _, dir := range game.Directions {
			p := from.p.Add(dir.Delta())
			if seen[p] || avoidSoft && w.BallDangerSoft[p] || !movement.CanStep(from.p, p, from.crossed) || w.StepHazard(p, m.Equipment.Cap) || w.CautionDanger(m, p) {
				continue
			}
			path := append(slices.Clone(from.path), p)
			hits := w.BallContacts(m.Position, path)
			if game.BallDamage(hits-w.BallParking[p], m.Equipment.Cap) > 0 {
				continue
			}
			seen[p] = true
			if !occupied[p] && game.BallDamage(hits, m.Equipment.Cap) <= 0 {
				if !w.UnsafeStop(p) {
					return path
				}
				if forced == nil && w.SurvivesRearmingHatch(m, p, hits) {
					forced = path
				}
			}
			if w.Grid[p].Kind != game.Unknown {
				queue = append(queue, node{p, path, from.crossed || movement.OutsideAt(p)})
			}
		}
	}
	return forced
}

func validDash(w *game.World, m game.Mouse, a game.MouseAction) bool {
	if a.Target == "" || a.Heal != 0 || a.Facing != "" || a.Boost && m.Pocket.Cheese < 1 ||
		len(a.Path) == 0 || len(a.Path) > m.DashReach(a.Boost)+1 {
		return false
	}
	i := slices.IndexFunc(w.Enemy, func(e game.EnemyMouse) bool { return e.ID == a.Target })
	if i < 0 || !w.CanTarget(m, w.Enemy[i]) {
		return false
	}
	target := w.Enemy[i].Position
	stop := a.Landing(m.Position)
	if a.Path[len(a.Path)-1] != target || stop.Add(m.Facing.Delta()) != target ||
		!w.DashStopFree(m, stop) || !w.DashCellSafe(m, stop) {
		return false
	}
	movement := w.StepsFor(m)
	from, crossed := m.Position, false
	for _, p := range a.TravelPath() {
		if from.Dist(p) != 1 || w.Grid[p].Kind == game.Unknown || !movement.CanStep(from, p, crossed) || !w.DashCellSafe(m, p) {
			return false
		}
		from, crossed = p, crossed || movement.OutsideAt(p)
	}
	return w.Grid[target].Kind != game.Unknown && movement.CanStep(stop, target, crossed)
}

func dashFallback(w *game.World, m game.Mouse, a game.MouseAction, path []game.Point) game.MouseAction {
	walk, _ := sanitize(w, m, game.MouseAction{ID: m.ID, Equip: a.Equip, Path: path})
	return walk
}
