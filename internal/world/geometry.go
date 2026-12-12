package world

import (
	"math"
	"slices"

	"datsescape/internal/game"
)

type circle struct{ x, y, r float64 }

// Center coordinates before solving the two normal equations. This avoids
// cancellation when a short arc has large absolute map coordinates.
func leastSquares(pts []game.Point) (circle, bool) {
	if len(pts) < 3 {
		return circle{}, false
	}
	var mx, my float64
	for _, p := range pts {
		mx += float64(p[0])
		my += float64(p[1])
	}
	n := float64(len(pts))
	mx /= n
	my /= n
	var xx, xy, yy, xz, yz, zz float64
	for _, p := range pts {
		x, y := float64(p[0])-mx, float64(p[1])-my
		z := x*x + y*y
		xx += x * x
		xy += x * y
		yy += y * y
		xz += x * z
		yz += y * z
		zz += z
	}
	det := xx*yy - xy*xy
	if det <= 1e-8*(xx+yy)*(xx+yy) {
		return circle{}, false
	}
	x, y := (xz*yy-yz*xy)/(2*det), (yz*xx-xz*xy)/(2*det)
	return circle{mx + x, my + y, math.Sqrt(zz/n + x*x + y*y)}, true
}

// FitCircle selects the consensus of well-separated triples, then refits all
// inliers. Sampling is deterministic so replay produces the same estimate.
func FitCircle(pts []game.Point) (game.Estimate, bool) {
	points := slices.Clone(pts)
	slices.SortFunc(points, pointOrder)
	points = slices.Compact(points)
	if len(points) < 3 {
		return game.Estimate{}, false
	}
	seeds := points
	if len(points) > 18 {
		seeds = make([]game.Point, 18)
		for i := range seeds {
			seeds[i] = points[i*(len(points)-1)/(len(seeds)-1)]
		}
	}
	bestCount, bestErr := 0, math.Inf(1)
	var best circle
	for i, a := range seeds {
		for j := i + 1; j < len(seeds); j++ {
			for _, c := range seeds[j+1:] {
				model, ok := leastSquares([]game.Point{a, seeds[j], c})
				if !ok {
					continue
				}
				tolerance := max(1.1, model.r*0.012)
				count, errSum := 0, 0.0
				for _, p := range points {
					e := residual(p, model)
					if e <= tolerance {
						count++
						errSum += e * e
					}
				}
				if count > bestCount || count == bestCount && errSum < bestErr {
					best, bestCount, bestErr = model, count, errSum
				}
			}
		}
	}
	if bestCount < 3 || bestCount*2 < len(points) {
		return game.Estimate{}, false
	}
	inliers := make([]game.Point, 0, bestCount)
	for _, p := range points {
		if residual(p, best) <= max(1.1, best.r*0.012) {
			inliers = append(inliers, p)
		}
	}
	c, ok := leastSquares(inliers)
	if !ok {
		return game.Estimate{}, false
	}
	return game.Estimate{Valid: true, Center: game.Point{int(math.Round(c.x)), int(math.Round(c.y))}, Radius: c.r, Method: "perimeter fit"}, true
}
func residual(p game.Point, c circle) float64 {
	return math.Abs(math.Hypot(float64(p[0])-c.x, float64(p[1])-c.y) - c.r)
}
func pointOrder(a, b game.Point) int {
	if a.Less(b) {
		return -1
	}
	if a == b {
		return 0
	}
	return 1
}

type spawnSite struct {
	anchor game.Point
	inward game.Point
	group  int
	cells  []game.Point
}

func (t *Tracker) ensureSite(group int, p game.Point) int {
	for i, s := range t.sites {
		if s.group == group {
			return i
		}
	}
	t.nextSpawnGroup = max(t.nextSpawnGroup, group)
	t.sites = append(t.sites, spawnSite{anchor: p, group: group})
	t.geometryDirty = true
	return len(t.sites) - 1
}

func (t *Tracker) siteFor(p game.Point) int {
	nearest, distance := -1, 6
	for i, s := range t.sites {
		for _, cell := range s.cells {
			if d := cell.Dist(p); d < distance && t.roomConnected(cell, p) {
				nearest, distance = i, d
			}
		}
	}
	if nearest >= 0 {
		return nearest
	}
	return t.ensureSite(t.nextSpawnGroup+1, p)
}

func (t *Tracker) markSpawn(p game.Point, group int) {
	w := &t.World
	if w.Grid[p].Kind == game.ExitConfirmed {
		return
	}
	if w.Grid[p].Kind != game.Spawn {
		t.Spawns = append(t.Spawns, p)
	}
	w.SetCell(p, game.Cell{Kind: game.Spawn, LastSeenTurn: w.TurnNo, SpawnGroup: group})
	i := t.ensureSite(group, p)
	if !slices.Contains(t.sites[i].cells, p) {
		t.sites[i].cells = append(t.sites[i].cells, p)
	}
}

func (t *Tracker) mergeSpawnSites(groups map[int]bool, target int, anchor game.Point) {
	w := &t.World
	t.sites = slices.DeleteFunc(t.sites, func(s spawnSite) bool { return s.group != target && groups[s.group] })
	i := t.ensureSite(target, anchor)
	cells := t.sites[i].cells[:0]
	for p, c := range w.Grid {
		if c.Kind == game.Spawn && groups[c.SpawnGroup] {
			if c.SpawnGroup != target {
				c.SpawnGroup = target
				w.SetCell(p, c)
			}
			cells = append(cells, p)
		}
	}
	slices.SortFunc(cells, pointOrder)
	t.sites[i].cells = cells
	for id, group := range w.MouseSpawnGroup {
		if groups[group] {
			w.MouseSpawnGroup[id] = target
		}
	}
	t.geometryDirty = true
	t.surveyCount = -1
}

// Record an outward crossing only after the arena grants spawn immunity.
func (t *Tracker) observeDoor(from game.Point, path []game.Point, group int) {
	w := &t.World
	for _, q := range path {
		if w.Grid[from].Kind == game.Spawn && w.Grid[from].SpawnGroup == group && w.Grid[q].Kind != game.Spawn {
			for i, dir := range game.Directions {
				side := game.Directions[(i+1)%4].Delta()
				if from.Add(dir.Delta()) == q && w.Grid[from.Add(side)].Kind == game.Wall && w.Grid[from.Sub(side)].Kind == game.Wall {
					w.SpawnDoors[from] = dir
				}
			}
		}
		from = q
	}
}

// Birth observations can bridge unseen floor, but cannot cross a known wall
// into a different room. Restrict the connection to the footprint of the room.
func (t *Tracker) roomConnected(a, b game.Point) bool {
	if a == b {
		return true
	}
	const radius = 12
	if a.Dist(b) > 2*radius {
		return false
	}
	lo := game.Point{min(a[0], b[0]) - 1, min(a[1], b[1]) - 1}
	hi := game.Point{max(a[0], b[0]) + 1, max(a[1], b[1]) + 1}
	queue := []game.Point{a}
	seen := map[game.Point]bool{a: true}
	for i := 0; i < len(queue); i++ {
		for _, dir := range game.Directions {
			q := queue[i].Add(dir.Delta())
			if q[0] < lo[0] || q[0] > hi[0] || q[1] < lo[1] || q[1] > hi[1] || seen[q] || t.World.Grid[q].Kind == game.Wall {
				continue
			}
			if q == b {
				return true
			}
			seen[q] = true
			queue = append(queue, q)
		}
	}
	return false
}

// Split birth observations at solid walls before merging personal spawn sites.
func (t *Tracker) confirmCohort(mice []game.Mouse) {
	for len(mice) > 0 {
		component := []game.Mouse{mice[0]}
		remaining := slices.Clone(mice[1:])
		for i := 0; i < len(component); i++ {
			rest := remaining[:0]
			for _, m := range remaining {
				if t.roomConnected(component[i].Position, m.Position) {
					component = append(component, m)
				} else {
					rest = append(rest, m)
				}
			}
			remaining = rest
		}
		t.confirmRoomGroup(component)
		mice = remaining
	}
}

func (t *Tracker) confirmRoomGroup(mice []game.Mouse) {
	if len(mice) == 0 {
		return
	}
	w := &t.World
	groups := make(map[int]bool)
	for _, m := range mice {
		if cell := w.Grid[m.Position]; cell.Kind == game.Spawn && cell.SpawnGroup > 0 {
			groups[cell.SpawnGroup] = true
		}
		for _, site := range t.sites {
			if slices.ContainsFunc(site.cells, func(p game.Point) bool { return p.Dist(m.Position) < 6 && t.roomConnected(p, m.Position) }) {
				groups[site.group] = true
			}
		}
	}
	target := 0
	for group := range groups {
		t.nextSpawnGroup = max(t.nextSpawnGroup, group)
		if target == 0 || group < target {
			target = group
		}
	}
	if target == 0 {
		target = t.nextSpawnGroup + 1
	} else if len(groups) > 1 {
		t.mergeSpawnSites(groups, target, mice[0].Position)
	}
	for _, m := range mice {
		t.markSpawn(m.Position, target)
		if m.ID != "" && w.Grid[m.Position].Kind == game.Spawn {
			w.MouseSpawnGroup[m.ID] = target
			if _, ok := w.MouseSpawnStart[m.ID]; !ok {
				w.MouseSpawnStart[m.ID] = m.Position
			}
		}
	}
}

// Perimeter evidence uses the native dimensions, independent of exit estimates.
func (t *Tracker) onRim(p game.Point) bool {
	size := t.World.MapSize()
	if size == [2]int{} || !t.World.InBounds(p) {
		return false
	}
	r := max(0, min(size[0], size[1])/2-25)
	d := p.Sub(game.Point{size[0] / 2, size[1] / 2})
	return d[0]*d[0]+d[1]*d[1] >= r*r
}

// A direct server report also identifies a room on legacy arenas without size.
func (t *Tracker) observeSpawn(p game.Point) {
	if !t.World.InBounds(p) || t.World.Grid[p].Kind == game.ExitConfirmed {
		return
	}
	if cell := t.World.Grid[p]; cell.Kind == game.Spawn {
		t.markSpawn(p, cell.SpawnGroup)
		return
	}
	for _, dir := range game.Directions {
		if cell := t.World.Grid[p.Add(dir.Delta())]; cell.Kind == game.Spawn {
			t.markSpawn(p, cell.SpawnGroup)
			return
		}
	}
	i := t.siteFor(p)
	t.markSpawn(p, t.sites[i].group)
}

// Bind a room using the position at the event. Callers decide separately
// whether the mouse is still in that room in the current arena.
func (t *Tracker) confirmRoom(id string, p game.Point) {
	w := &t.World
	if !w.InBounds(p) {
		return
	}
	if group := w.MouseSpawnGroup[id]; group != 0 && w.MouseSpawnStart[id].Dist(p) <= 12 && w.Grid[p].Kind != game.Spawn {
		t.markSpawn(p, group)
	} else {
		t.observeSpawn(p)
	}
	cell := w.Grid[p]
	if cell.Kind != game.Spawn {
		return
	}
	if _, known := w.MouseSpawnStart[id]; !known {
		w.MouseSpawnStart[id], w.MouseSpawnGroup[id] = p, cell.SpawnGroup
	}
}

func freshMouse(m game.Mouse) bool {
	return m.HP == 100 && m.ImmunityTurns == 0 && m.Pocket == (game.Pocket{}) && m.Equipment == (game.Equipment{})
}

func (t *Tracker) leftRoom(id string) {
	life := t.mouseLife[id]
	life.exited = true
	t.mouseLife[id] = life
	t.World.MouseSpawn[id] = game.SpawnOutside
}

func (t *Tracker) updateMouseSpawn(index int) {
	w := &t.World
	frame := &t.arenaTimes[index]
	var cohort []game.Mouse
	for _, m := range frame.mice {
		if m.HP <= 0 {
			continue
		}
		if index > 0 && frame.turn != t.tripStartTurn && freshMouse(m) &&
			!slices.ContainsFunc(t.arenaTimes[index-1].mice, func(old game.Mouse) bool { return old.ID == m.ID && old.HP > 0 }) {
			delete(w.MouseSpawn, m.ID)
			delete(w.MouseSpawnStart, m.ID)
			delete(w.MouseSpawnGroup, m.ID)
			t.mouseLife[m.ID] = spawnLife{startTurn: frame.turn}
		}
		start, started := w.MouseSpawnStart[m.ID]
		if m.ImmunityTurns > 0 || started && m.Position.Dist(start) > 12 {
			t.leftRoom(m.ID)
			continue
		}
		if state, seen := w.MouseSpawn[m.ID]; seen && (frame.turn != 1 || state == game.SpawnOutside) {
			continue
		}
		rim := t.onRim(m.Position)
		maze := m.HP < 100 || m.Pocket != (game.Pocket{}) || m.Equipment != (game.Equipment{})
		switch {
		case rim && (frame.turn == 1 || index > 0 && !maze):
			if frame.turn == 1 || frame.turn == t.tripStartTurn {
				cohort = append(cohort, m)
			} else {
				t.confirmRoom(m.ID, m.Position)
			}
			w.MouseSpawn[m.ID] = game.SpawnInside
		case frame.turn > 1 && (maze || w.MapSize() != [2]int{} && !rim):
			w.MouseSpawn[m.ID] = game.SpawnOutside
		default:
			w.MouseSpawn[m.ID] = game.SpawnUnknown
		}
	}
	t.confirmCohort(cohort)
	for _, id := range frame.denied {
		if frame.turn > max(t.tripStartTurn, t.mouseLife[id].startTurn) {
			t.leftRoom(id)
		}
	}
}

func (t *Tracker) forgetInheritedExit() {
	w := &t.World
	for _, p := range w.Confirmed {
		t.clearExitCell(p)
	}
	w.Confirmed, t.inheritedExit = nil, false
}

func (t *Tracker) clearExitCell(p game.Point) {
	c := t.World.Grid[p]
	if c.Kind == game.ExitConfirmed {
		c.Kind = game.Unknown
		if c.LastSeenTurn >= 0 {
			c.Kind = game.Floor
		}
		t.World.SetCell(p, c)
	}
}

func (t *Tracker) updateEstimate(cfg game.Config, boundary []game.Point) {
	w := &t.World
	if size := w.MapSize(); size != [2]int{} {
		w.Estimate.Radius = float64(min(size[0], size[1]) / 2)
		if len(w.Confirmed) == 0 || t.inheritedExit {
			w.Estimate.Valid, w.Estimate.Method = true, "arena size"
			w.Estimate.Center = game.Point{size[0] / 2, size[1] / 2}
		}
		return
	}
	for _, p := range boundary {
		if !slices.Contains(t.border, p) {
			t.border = append(t.border, p)
		}
	}
	if len(w.Confirmed) > 0 && !t.inheritedExit {
		if w.Estimate.Radius <= 0 {
			w.Estimate.Radius = cfg.InitialRadius
		}
		return
	}
	if count := len(t.sites) + len(t.border); count != t.surveyCount {
		t.surveyCount = count
		// Actual spawns and border hits constrain the circle independently
		// of the initial radius, even when no spawn mouth has been seen.
		points := make([]game.Point, 0, count)
		for _, site := range t.sites {
			points = append(points, site.anchor)
		}
		for _, p := range t.border {
			if !slices.ContainsFunc(points, func(q game.Point) bool { return q.Dist(p) < 6 }) {
				points = append(points, p)
			}
		}
		t.survey, _ = FitCircle(points)
		t.geometryDirty = true
	}
	shifted := func(center game.Point) bool {
		d := t.survey.Center.Sub(center)
		return t.survey.Valid && math.Hypot(float64(d[0]), float64(d[1])) > 40
	}
	if t.inheritedExit {
		if !shifted(w.Estimate.Center) && !(t.survey.Valid && math.Abs(w.Estimate.Radius-t.survey.Radius) > 40) {
			return
		}
		t.forgetInheritedExit()
		w.Estimate = t.survey
		return
	}
	radius := cfg.InitialRadius
	if t.survey.Valid && (cfg.PriorCenter == nil || shifted(*cfg.PriorCenter) || t.ExitHint != nil && shifted(*t.ExitHint)) {
		w.Estimate = t.survey
		return
	}
	if t.ExitHint != nil {
		w.Estimate = game.Estimate{Valid: true, Center: *t.ExitHint, Radius: radius, Method: "cached exit hint"}
		return
	}
	if cfg.PriorCenter != nil {
		w.Estimate = game.Estimate{Valid: true, Center: *cfg.PriorCenter, Radius: radius, Method: "prior center"}
		if t.survey.Valid {
			w.Estimate.Radius = t.survey.Radius
		}
		return
	}
	if w.Estimate.Method == "prior center" {
		w.Estimate, t.prior = game.Estimate{}, game.Estimate{}
	}
	// A mouth is an observed walkable edge leading out of a spawn pocket.
	for i := range t.sites {
		s := &t.sites[i]
		if s.inward != (game.Point{}) {
			continue
		}
		var best int
		for _, p := range t.Spawns {
			if w.Grid[p].SpawnGroup != s.group {
				continue
			}
			for _, dir := range game.Directions {
				d := dir.Delta()
				next := p.Add(d)
				run := 0
				for run < 8 && w.Grid[next].Kind == game.Floor {
					run++
					next = next.Add(d)
				}
				if run > best {
					best = run
					s.inward = d
				}
			}
		}
	}
	if len(t.sites) == 0 {
		return
	}
	first := t.sites[0]
	if first.inward == (game.Point{}) {
		return
	}
	initial := game.Estimate{Valid: true, Radius: radius, Method: "spawn corridor",
		Center: game.Point{first.anchor[0] + int(math.Round(float64(first.inward[0])*radius)), first.anchor[1] + int(math.Round(float64(first.inward[1])*radius))}}
	// With two spawns solve P1 + R*n1 = P2 + R*n2 for a common radius.
	// When the inward axes are parallel or unobserved, use the two possible
	// circle centers at the prior radius and choose the one nearer the prior.
	if len(t.sites) >= 2 {
		other := t.sites[1]
		b := other.anchor.Sub(first.anchor)
		dx, dy := float64(b[0]), float64(b[1])
		length := math.Hypot(dx, dy)
		if length > 6 {
			r := max(radius, length/2)
			n := first.inward.Sub(other.inward)
			if other.inward != (game.Point{}) && n != (game.Point{}) {
				fit := (dx*float64(n[0]) + dy*float64(n[1])) / float64(n[0]*n[0]+n[1]*n[1])
				if fit >= length/2 {
					r = fit
				}
			}
			h := math.Sqrt(max(0, r*r-length*length/4))
			mx, my := float64(first.anchor[0])+dx/2, float64(first.anchor[1])+dy/2
			var nearest game.Point
			best := math.Inf(1)
			for _, sign := range []float64{-1, 1} {
				x, y := mx+sign*h*dy/length, my-sign*h*dx/length
				d := math.Hypot(x-float64(initial.Center[0]), y-float64(initial.Center[1]))
				if d < best {
					best = d
					nearest = game.Point{int(math.Round(x)), int(math.Round(y))}
				}
			}
			initial = game.Estimate{Valid: true, Center: nearest, Radius: r, Method: "two spawns"}
		}
	}
	if t.prior != initial {
		t.prior = initial
		t.rim = make(map[int]game.Point)
		w.Estimate = initial
		t.geometryDirty = true
		// Re-bin remembered floor as well when the radius or spawn prior changes.
		for p, c := range w.Grid {
			if c.Kind != game.Wall {
				t.observeRim(p, initial)
			}
		}
	} else {
		for _, p := range w.Cells {
			t.observeRim(p, initial)
		}
	}
	if !t.geometryDirty {
		return
	}
	t.geometryDirty = false
	points := slices.Clone(t.border)
	for _, s := range t.sites {
		points = append(points, s.anchor)
	}
	// The outermost observed floor in separated angular sectors traces the
	// outer ring. Opposite sides of a small spawn room are one observation.
	for sector := range 36 {
		p, ok := t.rim[sector]
		if !ok {
			continue
		}
		near := slices.ContainsFunc(points, func(q game.Point) bool {
			return float64(q.Dist(p)) < max(5, initial.Radius*.10)
		})
		if !near {
			points = append(points, p)
		}
	}
	var span int
	for _, p := range points {
		span = max(span, p.Dist(first.anchor))
	}
	if len(points) < 3 || float64(span) < initial.Radius*.65 {
		return
	}
	if e, ok := FitCircle(points); ok && e.Radius >= initial.Radius*.45 && e.Radius <= initial.Radius*1.8 {
		w.Estimate = e
	}
}
func (t *Tracker) observeRim(p game.Point, e game.Estimate) {
	d := p.Sub(e.Center)
	r := math.Hypot(float64(d[0]), float64(d[1]))
	if r < e.Radius*.90 || r > e.Radius*1.10 {
		return
	}
	sector := int(math.Floor((math.Atan2(float64(d[1]), float64(d[0]))+math.Pi)*36/(2*math.Pi))) % 36
	old, ok := t.rim[sector]
	o := old.Sub(e.Center)
	r2, old2 := d[0]*d[0]+d[1]*d[1], o[0]*o[0]+o[1]*o[1]
	if !ok || r2 > old2 || r2 == old2 && p.Less(old) {
		t.rim[sector] = p
		t.geometryDirty = true
	}
}
