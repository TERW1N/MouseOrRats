package strategy

import (
	"maps"

	"datsescape/internal/game"
)

// The optimistic FlatNav wave can send a courier back towards an undiscovered
// shortcut. Maintain exact known-floor walking distances to the confirmed exit
// and consult them when observed radial progress stops.
type bankNavigation struct {
	round         string
	origin        game.Point
	distance      map[game.Point]int
	queue         []game.Point
	head, updated int
	shortSweeps   map[shortSweep]bool
}

func (b *bankNavigation) update(w *game.World, n *FlatNav) {
	root := w.Confirmed[0]
	// A changed sweep can invalidate even the unprocessed tail of this BFS.
	maskChanged := !maps.Equal(b.shortSweeps, n.shortSweeps)
	if maskChanged {
		b.shortSweeps = maps.Clone(n.shortSweeps)
	}
	if maskChanged || b.round != w.RoundID || b.distance == nil || root != b.origin || b.head == len(b.queue) && w.TurnNo-b.updated >= 36 {
		if b.distance == nil {
			b.distance = make(map[game.Point]int)
		}
		clear(b.distance)
		b.queue = b.queue[:0]
		b.head, b.updated, b.round, b.origin = 0, w.TurnNo, w.RoundID, root
		for _, q := range w.Confirmed {
			b.queue = append(b.queue, q)
			b.distance[q] = 1
		}
	}
	for limit := b.head + 1800; b.head < len(b.queue) && b.head < limit; b.head++ {
		p := b.queue[b.head]
		next := b.distance[p] + 1
		for _, dir := range game.Directions {
			q := p.Add(dir.Delta())
			if b.distance[q] != 0 {
				continue
			}
			kind := w.Grid[q].Kind
			if kind != game.Floor && kind != game.ExitCandidate && kind != game.ExitConfirmed || w.CautionAt(q) {
				continue
			}
			if len(n.shortSweeps) > 0 && kind == game.Floor && !n.passable(n.index(q)) {
				continue
			}
			if trap, ok := w.TrapsKnown[q]; ok && w.TurnNo+1 >= trap.ActiveAgainTurn {
				continue
			}
			b.distance[q] = next
			b.queue = append(b.queue, q)
		}
	}
}

func (d *dispatch) recoverBankRoute(b *bankNavigation) {
	// Consider an exact return route only after normal banking has stalled.
	// The exit field can then be shared by all remaining couriers.
	updated := false
	for i := range d.jobs {
		j := &d.jobs[i]
		m, r := j.mouse, j.route
		if j.mode != "" || j.spawn || m.Speed <= 0 || m.Pocket.Coins == 0 || m.Position.Dist(d.w.Confirmed[0]) <= 2*m.Speed || !r.bankActive && d.w.TurnNo-r.progressTurn < 40 {
			continue
		}
		if !updated {
			b.update(d.w, d.nav)
			updated = true
		}
		start := b.distance[m.Position]
		if start > 0 {
			if r.bankActive && start >= r.bankRem {
				r.bankMiss++
			} else {
				r.bankMiss = 0
			}
			r.bankRem = start
			if r.bankMiss < 3 {
				best := 0
				var end game.Point
				for _, slot := range j.search.order[1:j.search.count] {
					if int(j.search.localDist[slot]) > m.Speed {
						break
					}
					q := j.search.point(int(slot))
					left := b.distance[q]
					if left == 0 || left >= start || d.targets[q] || !d.free(m, q) || d.softDash(m, q) || m.Equipment.Cap == 0 && d.w.BallDangerSoft[q] {
						continue
					}
					progress := (start-left)*8 - int(j.search.trailCost[slot])/max(1, d.cfg.UnwalkedPenalty)
					if progress > best && d.safePath(j, j.search.path(q, m.Speed)) {
						best, end = progress, q
					}
				}
				if best > 0 {
					r.bankActive = true
					d.claim(j, "rejoin exit route", end)
					continue
				}
			}
		}
		r.bankActive = false
	}
}
