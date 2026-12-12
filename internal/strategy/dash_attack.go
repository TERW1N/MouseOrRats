package strategy

import (
	"cmp"

	"datsescape/internal/game"
	"datsescape/internal/world"
)

type dashChoice struct {
	id                         string
	stop                       game.Point
	tier, coins, damage, steps int
}

func (a dashChoice) better(b dashChoice) bool {
	return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(a.coins, b.coins),
		cmp.Compare(a.damage, b.damage), cmp.Compare(b.steps, a.steps), cmp.Compare(b.id, a.id)) > 0
}

func strikeDamage(facing game.Dir, e game.EnemyMouse) int {
	switch {
	case e.Equipment.Armor > 0:
		return 0
	case facing == e.Facing:
		return 50
	case facing.Delta().Add(e.Facing.Delta()) == (game.Point{}):
		return 20
	default:
		return 30
	}
}

// Use only this enemy's projection. A different nearby attacker must not
// license a laden courier to chase an unrelated target.
func (d *dispatch) blocksCourier(j *job, e game.EnemyMouse) bool {
	if e.DashCooldown > 1 {
		return false
	}
	w := *d.w
	w.Enemy = []game.EnemyMouse{e}
	w.DashHits = nil
	world.ProjectDashes(&w)
	for _, q := range j.action.Path {
		if w.DashDanger[q] || w.DashNextSoft[q] {
			return true
		}
	}
	return w.DashDanger[j.mouse.Position] || w.DashNextSoft[j.mouse.Position]
}

// Keep immediate deposits ahead of combat even if a small pocket or a
// nearby pickup kept the ordinary planner from assigning an exit.
func (d *dispatch) bankBeforeDash(j *job) bool {
	m := j.mouse
	if d.bankLanding(m, j.action.Landing(m.Position)) {
		return true
	}
	if m.Pocket.Coins == 0 {
		return false
	}
	for _, q := range d.w.Confirmed {
		if n := j.search.steps(q); n > 0 && n <= m.Speed && d.free(m, q) {
			path := j.search.path(q, m.Speed)
			if d.safePath(j, path) {
				d.release(j)
				j.action.Path, j.mode, j.target = path, "exit", q
				return true
			}
		}
	}
	return false
}

// Keep the ordinary plan until a complete, safe strike wins. Build at most
// one known-floor tree per attacker, shared by all its visible targets.
func (d *dispatch) considerDash(j *job) {
	m, w := j.mouse, d.w
	if j.spawn || m.ImmunityTurns != 0 || m.DashCooldown != 0 || j.action.Heal != 0 || j.action.Facing != "" ||
		radial(m.Position, d.nav.pinchCenter) >= d.nav.pinchRadius-50 || d.bankLanding(m, j.action.Landing(m.Position)) {
		return
	}
	full := m.Pocket.Coins >= 4 && len(w.Confirmed) > 0
	reach := m.DashReach(m.Pocket.Cheese > 0)
	movement := w.StepsFor(m)
	var best dashChoice
	var search *localSearch
	for _, e := range w.Enemy {
		if !w.CanTarget(m, e) {
			continue
		}
		damage := strikeDamage(m.Facing, e)
		if damage == 0 || d.cfg.SelectiveDash && e.HP > damage && e.Pocket.Coins < 2 && e.DashCooldown > 1 {
			continue
		}
		stop := e.Position.Sub(m.Facing.Delta())
		if m.Position.Dist(stop) > reach || !d.canLand(m, stop) || !w.DashStopFree(m, stop) || !w.DashCellSafe(m, stop) ||
			d.dashDamage(m, stop, m.Facing) >= m.HP || !movement.CanStep(stop, e.Position, false) {
			continue
		}
		// Before the hit the victim can turn (minimum 20 damage), heal
		// instead, or counter-dash away when off cooldown.
		finish := e.HP <= 20 && e.Pocket.Cheese == 0 && e.DashCooldown > 0
		if full && !(finish && e.Pocket.Coins >= 2) && !d.blocksCourier(j, e) {
			continue
		}
		if search == nil {
			search = d.bypass
			search.buildTree(d.nav, m, reach, false, false, true)
		}
		steps := search.steps(stop)
		if steps < 0 || steps > m.DashReach(false) && (e.Pocket.Coins == 0 || m.Pocket.Cheese < 2 && !(finish && e.Pocket.Coins >= 2)) {
			continue
		}
		tier := 1
		if finish && e.Pocket.Coins > 0 {
			tier = 3
		} else if e.Pocket.Coins > 0 || e.DashCooldown <= 1 {
			tier = 2
		}
		c := dashChoice{e.ID, stop, tier, e.Pocket.Coins, damage, steps}
		if c.better(best) {
			best = c
		}
	}
	if best.id == "" || d.bankBeforeDash(j) {
		return
	}
	path := append(search.path(best.stop, reach), best.stop.Add(m.Facing.Delta()))
	d.release(j)
	j.action = game.MouseAction{ID: m.ID, Target: best.id, Path: path, Boost: best.steps > m.DashReach(false)}
	j.mode, j.target = "dash", best.stop
}
