package strategy

import (
	"datsescape/internal/game"
	"slices"
)

const soloWindow = 35

type soloSample struct {
	best   float64
	floors int
}

// The first solo frame is a baseline. Each additional frame must confirm
// exactly one accepted turn by the same mouse. Keep the expedition minimum
// separate from routeState.best, which resets during escape manoeuvres.
type soloSurvey struct {
	id          string
	turn, count int
	now         soloSample
	history     [soloWindow]soloSample
	stalled     bool
}

func (s *soloSurvey) observe(w *game.World, n *FlatNav, center game.Point) {
	if s.turn == w.TurnNo && s.id != "" && len(w.Mice) == 1 && s.id == w.Mice[0].ID {
		return
	}
	for _, m := range w.Mice {
		if r := radial(m.Position, center); s.now.best == 0 || r < s.now.best {
			s.now.best = r
		}
	}
	s.stalled = false
	if len(w.Mice) != 1 || w.Mice[0].HP <= 0 {
		s.id, s.count = "", 0
		return
	}
	m, cmd := w.Mice[0], w.LastAccepted
	confirmed := s.id == m.ID && s.turn+1 == w.TurnNo && cmd.RoundID == w.RoundID && cmd.TurnNo == s.turn && !cmd.Recall &&
		slices.ContainsFunc(cmd.Mice, func(a game.MouseAction) bool { return a.ID == m.ID })
	s.id, s.turn = m.ID, w.TurnNo
	if !confirmed {
		s.count = 0
		s.now.floors = 0
	} else {
		// Read the journal before FlatNav consumes it. Repeated notifications for
		// the same point (e.g. a simultaneous trap update) count only once.
		fresh := make(map[game.Point]bool)
		for _, q := range w.DirtyCells {
			if i := n.index(q); i >= 0 && n.cellKind[i] == game.Unknown && w.Grid[q].Kind == game.Floor {
				fresh[q] = true
			}
		}
		s.now.floors += len(fresh)
	}
	slot := s.count % soloWindow
	if s.count >= soloWindow {
		old := s.history[slot]
		s.stalled = old.best-s.now.best < 10 && s.now.floors-old.floors < 25
	}
	s.history[slot] = s.now
	s.count++
}

func (d *dispatch) stuckSoloRecall(j *job) bool {
	w, r, n := d.w, j.route, d.nav
	radius := radial(j.mouse.Position, n.center)
	if j.spawn || radius < 215 || w.TurnsRemaining() < 80 || len(w.Confirmed) > 0 || len(w.EvacuationCells) > 0 {
		return false
	}
	if len(r.macroPath) > 1 && r.macroNoProgress < 3 && n.strictFrontier(n.index(r.macroGoal)) &&
		(radial(r.macroGoal, n.center) < radius || n.distance(n.index(r.macroGoal)) < n.distance(n.index(j.mouse.Position))) {
		return false
	}
	return j.mode != "probe frontier" && j.mode != "look at frontier"
}
