package strategy

import (
	"cmp"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

// A proposal has no effect until the entire command passes the wire validator.
type strike struct {
	mouse, victim, damage int
	stop                  game.Point
	action                game.MouseAction
}

type health struct {
	hp, armor, hits int
}

func (d *dispatch) strikes() []strike {
	var options []strike
	w := d.w
	hunter := d.cfg.CombatMode == game.CombatRingHunter
	for i := range d.jobs {
		j := &d.jobs[i]
		m := j.mouse
		if j.spawn || m.DashCooldown != 0 || j.action.Heal != 0 || j.mode == "face threat" ||
			hunter && m.HP <= 30 && m.Pocket.Cheese == 0 ||
			!hunter && (m.Pocket.Coins >= 2 || m.Pocket.Coins > 0 && len(w.Confirmed) > 0 || d.bankLanding(m, j.action.Landing(m.Position))) {
			continue
		}
		reach := m.DashReach(m.Pocket.Cheese > 0)
		var search *localSearch
		for k, e := range w.Enemy {
			stop := e.Position.Sub(m.Facing.Delta())
			if !w.CanTarget(m, e) || m.Position.Dist(stop) > reach || !w.DashStopFree(m, stop) ||
				!w.DashCellSafe(m, stop) || j.route.blocked[stop] > w.TurnNo || w.Grid[e.Position].Kind == game.Unknown {
				continue
			}
			if search == nil {
				search = d.bypass
				search.buildTree(d.nav, m, reach, false, false, true)
			}
			n := search.steps(stop)
			if n < 0 {
				continue
			}
			a := game.MouseAction{ID: m.ID, Target: e.ID, Boost: n > m.DashReach(false), Path: append(search.path(stop, reach), e.Position)}
			// Armor is applied in reservation order, never separately to each candidate.
			e.Equipment.Armor = 0
			options = append(options, strike{i, k, strikeDamage(m.Facing, e), stop, a})
		}
	}
	return options
}

// Attacking drops our immunity before evacuation. The only threat we can
// discount is a certain kill that cannot heal, turn to survive, or dash away.
func (d *dispatch) safeStrike(m game.Mouse, e game.EnemyMouse, stop game.Point, certain bool) bool {
	w := d.w
	dangerous := func(w *game.World) bool {
		hits := w.DashHits[stop]
		return incoming(hits, m.Facing, m.Equipment.Armor > 0) >= m.HP ||
			m.HP <= 50 && m.Equipment.Armor == 0 && (w.DashNextSoft[stop] || w.DashDanger[stop] && hits == [4]int{})
	}
	if !dangerous(w) {
		return true
	}
	if !certain || e.DashCooldown != 1 || !w.DashNextSoft[stop] || w.DashDanger[stop] || w.DashHits[stop] != [4]int{} {
		return false
	}
	others := *w
	others.DashHits = nil
	others.Enemy = slices.DeleteFunc(slices.Clone(w.Enemy), func(x game.EnemyMouse) bool { return x.ID == e.ID })
	world.ProjectDashes(&others)
	return !dangerous(&others)
}

// Resolve distinct attack sides, then re-score the remaining options against
// the projected HP and armor. Jobs are in ID order even for shuffled arenas.
func (d *dispatch) focusFire() {
	options := d.strikes()
	if len(options) == 0 {
		return
	}
	w := d.w
	remaining := make([]health, len(w.Enemy))
	for k, e := range w.Enemy {
		remaining[k] = health{e.HP, e.Equipment.Armor, 0}
	}
	hunter := d.cfg.CombatMode == game.CombatRingHunter
	for len(options) > 0 {
		best, score := -1, -1
		for i, c := range options {
			m, e, h := d.jobs[c.mouse].mouse, w.Enemy[c.victim], remaining[c.victim]
			if h.hp <= 0 || d.result.Mice[c.mouse].Target != "" || !d.canLand(m, c.stop) {
				continue
			}
			kill := h.armor == 0 && c.damage >= h.hp
			back := h.armor == 0 && c.damage == 50
			if c.action.Boost && !kill && !back || !kill && (hunter && m.ImmunityTurns > 2 && !back || !hunter && m.ImmunityTurns > 1) {
				continue
			}
			certain := kill && e.HP <= 20*(h.hits+1-e.Equipment.Armor) && e.Pocket.Cheese == 0 && e.DashCooldown > 0
			if !d.safeStrike(m, e, c.stop, certain) {
				continue
			}
			// A second identical facing is not another side of the target.
			combo := h.hits > 0
			for _, other := range options {
				if other.victim == c.victim && other.stop != c.stop && d.result.Mice[other.mouse].Target == "" && d.canLand(d.jobs[other.mouse].mouse, other.stop) {
					combo = true
					break
				}
			}
			tier := 1
			switch {
			case kill:
				tier = 6
			case combo:
				tier = 5
			case h.armor > 0:
				tier = 0
			case back:
				tier = 4
			case c.damage == 30:
				tier = 3
			case h.hp < 100:
				tier = 2
			}
			damage := c.damage
			if h.armor > 0 {
				damage = 50 - damage
			}
			value := tier*10000 + damage*10 + 100 - h.hp - len(c.action.Path)
			if h.hits > 0 {
				value += 2000
			}
			if certain {
				value += 1000
			}
			if e.Pocket.Cheese == 0 {
				value += 50
			}
			if e.DashCooldown > 0 {
				value += 80
			}
			if c.action.Boost {
				value -= 40
			}
			if best < 0 || value > score || value == score && cmp.Or(cmp.Compare(c.action.Target, options[best].action.Target), cmp.Compare(c.action.ID, options[best].action.ID)) < 0 {
				best, score = i, value
			}
		}
		if best < 0 {
			break
		}
		c := options[best]
		options = slices.Delete(options, best, best+1)
		j := &d.jobs[c.mouse]
		walk := d.result.Mice[c.mouse]
		d.result.Mice[c.mouse] = c.action
		if _, warnings := rules.ValidateAndSanitize(w, d.result); len(warnings) > 0 {
			// A rejected dash must not become a truncated strike path.
			d.result.Mice[c.mouse] = walk
			if _, notes := rules.ValidateAndSanitize(w, d.result); len(notes) > 0 {
				// No further damage reservations on an uncertain walk set.
				return
			}
			continue
		}
		delete(d.ends, walk.Landing(j.mouse.Position))
		d.ends[c.stop] = j.mouse.ID
		d.result.Goals[j.mouse.ID] = game.Goal{Mode: "dash", Target: c.stop}
		if j.macroScout {
			j.route.macroExpected = c.stop
		}
		h := &remaining[c.victim]
		if h.armor > 0 {
			h.armor--
		} else {
			h.hp -= c.damage
		}
		h.hits++
	}
}
