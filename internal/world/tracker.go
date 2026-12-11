package world

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

type pendingEvac struct {
	mouseID           string
	cell              *game.Point
	needsLog          bool
	since             time.Time
	coins, trip, turn int
}
type tripScore struct{ points, losses int }
type arenaTime struct {
	turn int
	at   time.Time
}

type mouseTurn struct {
	id   string
	turn int
}

type Tracker struct {
	trapStops            map[mouseTurn]game.Point
	World                game.World
	ExitHint             *game.Point
	inheritedExit        bool
	nativeExitCells      []game.Point
	candidateBase        map[game.Point]game.CellKind
	DamageEvents         DamageEvents
	LossEvents           LossEvents
	CoinsDelivered       int
	Spawns               []game.Point
	sites                []spawnSite
	prior                game.Estimate
	rim                  map[int]game.Point
	border               []game.Point
	surveyCount          int
	survey               game.Estimate
	geometryDirty        bool
	sent                 game.Command
	pending              []pendingEvac
	tripScores           []tripScore
	seenLogs             map[string]bool
	arenaTimes           []arenaTime
	firstTurn, tripTurns int
	inTrip               bool
}

// PendingDisappearances includes unresolved mice from previous trips this round.
func (t *Tracker) PendingDisappearances() int { return len(t.pending) }

func (t *Tracker) reset(s game.Snapshot, cfg game.Config) {
	confirmed := slices.Clone(t.World.Confirmed)
	slices.SortFunc(confirmed, pointOrder)
	confirmed = slices.Compact(confirmed)
	if t.World.MapSize() != s.MapSize() {
		confirmed, t.ExitHint = nil, nil
	}
	*t = Tracker{
		ExitHint: t.ExitHint, inheritedExit: len(confirmed) > 0, candidateBase: make(map[game.Point]game.CellKind),
		World: game.World{Grid: make(game.Grid), Loot: make(map[game.Point]game.Loot), TrapsKnown: make(map[game.Point]game.Trap),
			BagBlocked: make(map[string]map[game.Point]string), Confirmed: confirmed,
			OwnSafe: make(map[game.Point]bool), EnemySafe: make(map[game.Point]bool), Visits: make(map[game.Point]int), TurnDuration: time.Duration(cfg.TurnSeconds * float64(time.Second))},
		trapStops: make(map[mouseTurn]game.Point), firstTurn: s.TurnNo, seenLogs: make(map[string]bool),
	}
	for _, p := range confirmed {
		t.World.SetCell(p, game.Cell{Kind: game.ExitConfirmed, LastSeenTurn: -1})
	}
	if len(confirmed) > 0 {
		t.World.Estimate = knownExitAnchor(confirmed, "persisted exit")
		t.World.Estimate.Radius = cfg.InitialRadius
	}
}

func knownExitAnchor(cells []game.Point, method string) game.Estimate {
	lo, hi := game.ExitBounds(cells)
	center := game.Point{lo[0] + (hi[0]-lo[0])/2, lo[1] + (hi[1]-lo[1])/2}
	return game.Estimate{Valid: true, Center: center, Method: method}
}

// Remember only an accepted command. A 400, failed POST or stale arena
// must never be used as evidence of a blocked cell or an evacuation.
func (t *Tracker) Remember(cmd game.Command) {
	cmd.Mice = slices.Clone(cmd.Mice)
	for i := range cmd.Mice {
		cmd.Mice[i].Path = slices.Clone(cmd.Mice[i].Path)
	}
	t.sent = cmd
}

// Update requests logs for ambiguous disappearances and observed damage.
// now and end are on the same clock, also when driving the tracker from JSONL.
func (t *Tracker) Update(s game.Snapshot, now, end time.Time, cfg game.Config) bool {
	w := &t.World
	if w.Grid == nil || w.RoundID != s.RoundID {
		t.reset(s, cfg)
	}
	prev, at := w.Snapshot, w.ObservedAt
	if prev.RoundID != "" && s.TurnNo < prev.TurnNo {
		return false
	}
	w.RoundEndAt = end
	size := s.MapSize()
	if size == [2]int{} {
		s.Size = prev.Size
	} else {
		if t.inheritedExit && prev.RoundID != "" && prev.MapSize() != size {
			t.forgetInheritedExit()
		}
		s.Size = &size
	}
	sizeChanged := prev.MapSize() != s.MapSize()
	if prev.RoundID != "" && s.TurnNo == prev.TurnNo {
		// A repeated poll may add static map data. Leave trip and move
		// processing on the original turn while admitting new observations.
		if sizeChanged || len(s.EvacuationCells) > 0 {
			w.Size = s.Size
			if len(s.EvacuationCells) > 0 {
				w.EvacuationCells = slices.Clone(s.EvacuationCells)
			}
			t.observeExitCells(s.EvacuationCells, sizeChanged)
			t.updateEstimate(cfg, nil)
			t.refreshCandidates()
			t.updateScore()
		}
		return false
	}
	if !at.IsZero() && s.TurnNo > prev.TurnNo {
		// Compare projected turn boundaries, removing polling-phase jitter.
		dt := now.Sub(at) + time.Duration((s.NextTurnIn-prev.NextTurnIn)*float64(time.Second))
		sample := dt / time.Duration(s.TurnNo-prev.TurnNo)
		if sample >= 50*time.Millisecond && sample <= time.Minute {
			w.TurnDuration = (3*w.TurnDuration + sample) / 4
		}
	}
	// Positions and pockets are compared to this cohort on the next tick,
	// even when a caller reuses its arena decode buffer.
	s.Mice = slices.Clone(s.Mice)
	s.Enemy = slices.Clone(s.Enemy)
	w.Snapshot, w.ObservedAt = s, now
	t.arenaTimes = append(t.arenaTimes, arenaTime{s.TurnNo, now})
	t.observeBagVisits(prev, s)
	previousRoom := make(map[string]int)
	if prev.RoundID == s.RoundID && prev.TurnNo+1 == s.TurnNo {
		for _, m := range prev.Mice {
			if c := w.Grid[m.Position]; c.Kind == game.Spawn && m.ImmunityTurns == 0 {
				previousRoom[m.ID] = c.SpawnGroup
			}
		}
	}
	paths := make(map[string][]game.Point)
	recent := t.sent.RoundID == s.RoundID && t.sent.TurnNo == s.TurnNo-1
	if recent {
		for _, a := range t.sent.Mice {
			paths[a.ID] = a.Path
		}
	}
	var boundary []game.Point
	for _, m := range s.Moves {
		path, accepted := paths[m.MouseID]
		t.observeMoveTrap(m, path)
		if accepted && m.Steps >= 0 && m.Steps <= len(path) {
			n := m.Steps
			if m.Reason == "trap" || m.Reason == "teleport" {
				n = max(0, n-1)
			} else if m.Position != nil {
				t.safe(w.OwnSafe, *m.Position)
			}
			for _, p := range path[:n] {
				t.safe(w.OwnSafe, p)
			}
		}
		if m.Steps < 0 || m.Steps >= len(path) {
			continue
		}
		blocked := path[m.Steps]
		switch m.Reason {
		case "spawn":
			i := t.siteFor(blocked)
			t.markSpawn(blocked, t.sites[i].group)
		case "wall", "border":
			w.SetCell(blocked, game.Cell{Kind: game.Wall, LastSeenTurn: s.TurnNo})
			if m.Reason == "border" && m.Position != nil {
				boundary = append(boundary, *m.Position)
			}
		}
	}
	for _, p := range s.Walls {
		w.SetCell(p, game.Cell{Kind: game.Wall, LastSeenTurn: s.TurnNo})
		delete(w.Loot, p)
	}
	for _, p := range s.Cells {
		c := w.Grid[p]
		if c.Kind == game.Unknown || c.Kind == game.Wall {
			c.Kind = game.Floor
		}
		c.LastSeenTurn = s.TurnNo
		w.SetCell(p, c)
		if c.Kind == game.ExitCandidate {
			t.candidateBase[p] = game.Floor
		}
		delete(w.Loot, p)
	}
	for _, m := range s.Mice {
		c := w.Grid[m.Position]
		if c.Kind == game.Unknown || c.Kind == game.Wall {
			c.Kind = game.Floor
		}
		c.LastSeenTurn = s.TurnNo
		w.SetCell(m.Position, c)
		delete(w.Loot, m.Position)
		w.Visits[m.Position] = s.TurnNo
		if group, inRoom := previousRoom[m.ID]; inRoom && m.ImmunityTurns == 0 && c.Kind == game.Floor {
			t.markSpawn(m.Position, group)
		} else if m.ImmunityTurns > 0 && c.Kind == game.Spawn {
			// Immunity is positive proof that the mouse has left the room.
			w.SetCell(m.Position, game.Cell{Kind: game.Floor, LastSeenTurn: s.TurnNo})
			t.Spawns = slices.DeleteFunc(t.Spawns, func(p game.Point) bool { return p == m.Position })
		}
	}
	t.observeExitCells(s.EvacuationCells, sizeChanged)
	t.enemyTrails(prev, s)
	t.updateLoot(s)
	live := make(map[string]int, len(s.Mice))
	for _, m := range s.Mice {
		live[m.ID] = m.HP
	}
	for id, blocked := range w.BagBlocked {
		for p := range blocked {
			if !w.Loot[p].Bag {
				delete(blocked, p)
			}
		}
		if _, alive := live[id]; !alive || len(blocked) == 0 {
			delete(w.BagBlocked, id)
		}
	}
	logs := len(s.TrapEvents) > 0 || recent && t.sent.Recall
	survivors := 0
	for _, m := range prev.Mice {
		if hp, alive := live[m.ID]; alive {
			logs = logs || hp < m.HP
			survivors++
			continue
		}
		if t.classify(m, prev.TurnNo, at, paths[m.ID], recent) {
			logs = true
		}
	}
	// Polling can skip the empty respawn interval. A wholly new cohort still
	// closes the previous expedition before opening the next one.
	if t.inTrip && (len(s.Mice) == 0 || len(prev.Mice) > 0 && survivors == 0) {
		t.finishTrip()
	}
	if !t.inTrip && len(s.Mice) > 0 {
		t.inTrip = true
		e := &w.Expedition
		e.Number++
		e.StartTurn = s.TurnNo
		e.StartMice = len(s.Mice)
		e.Losses, e.Evacuated, e.DeliveredCoins, e.PendingDisappearances = 0, 0, 0, 0
		t.tripScores = append(t.tripScores, tripScore{})
		t.startRoom()
	}
	t.updateEstimate(cfg, boundary)
	t.refreshCandidates()
	t.updateScore()
	updateHazards(w, s.TurnNo-prev.TurnNo)
	return logs
}

func (t *Tracker) observeBagVisits(prev, s game.Snapshot) {
	if prev.RoundID != s.RoundID || prev.TurnNo+1 != s.TurnNo || len(s.Bags) == 0 {
		return
	}
	for _, m := range s.Mice {
		p := m.Position
		if !t.World.Loot[p].Bag || !slices.ContainsFunc(s.Bags, func(b game.LootBag) bool { return b.Position == p }) {
			continue
		}
		for _, before := range prev.Mice {
			if before.ID == m.ID && before.Pocket == m.Pocket && before.Equipment == m.Equipment {
				blocked := t.World.BagBlocked[m.ID]
				if blocked == nil {
					blocked = make(map[game.Point]string)
					t.World.BagBlocked[m.ID] = blocked
				}
				blocked[p] = m.InventorySig()
				break
			}
		}
	}
}

func (t *Tracker) updateLoot(s game.Snapshot) {
	// Rebuild each observed pile from this snapshot. Some objects can be
	// reported on a mouse's cell even if that cell is omitted from cells[].
	ground := make(map[game.Point]game.Loot)
	for _, stack := range s.Coins {
		p := game.Point{stack[0], stack[1]}
		l := ground[p]
		l.Coins = stack[2]
		l.LastSeenTurn = s.TurnNo
		ground[p] = l
	}
	for _, stack := range s.Cheese {
		p := game.Point{stack[0], stack[1]}
		l := ground[p]
		l.Cheese = stack[2]
		l.LastSeenTurn = s.TurnNo
		ground[p] = l
	}
	for kind, pts := range [][]game.Point{s.Boots, s.Belts, s.Armors, s.Caps} {
		for _, p := range pts {
			l := ground[p]
			l.LastSeenTurn = s.TurnNo
			switch kind {
			case 0:
				l.Boots = 1
			case 1:
				l.Belt = 1
			case 2:
				l.Armor = 1
			case 3:
				l.Cap = 1
			}
			ground[p] = l
		}
	}
	for _, b := range s.Bags {
		l := ground[b.Position]
		if !l.Bag {
			l.Loose = &game.Inventory{Pocket: l.Pocket, Equipment: l.Equipment}
		}
		l.Bag = true
		l.HiddenBag = l.HiddenBag || b.Coins == 0 && b.Cheese == 0 && b.Boots == 0 && b.Belt == 0 && b.Armor == 0 && b.Cap == 0
		l.LastSeenTurn = s.TurnNo
		l.Coins += b.Coins
		l.Cheese += b.Cheese
		l.Armor += b.Armor
		l.Belt += b.Belt
		l.Boots += b.Boots
		l.Cap += b.Cap
		ground[b.Position] = l
	}
	for p, loot := range ground {
		t.World.Loot[p] = loot
	}
}
func (t *Tracker) finishTrip() {
	e := &t.World.Expedition
	t.tripScores[e.Number-1].losses = e.Losses
	e.Completed++
	t.tripTurns += max(1, t.World.TurnNo-e.StartTurn)
	e.AverageTurns = float64(t.tripTurns) / float64(e.Completed)
	t.inTrip = false
}

// A log may confirm a delivery after its expedition closed. Apply penalties
// in the original trip order, including that delivery in the correct trip.
func (t *Tracker) updateScore() {
	e := &t.World.Expedition
	score := 0
	for i, trip := range t.tripScores {
		score += trip.points
		if i < e.Completed {
			score = max(0, score-int((int64(score)*int64(trip.losses)+199)/200))
		}
		if i+1 == e.Completed {
			e.Rate = float64(score) / float64(t.tripTurns+5*e.Completed)
		}
	}
	e.Score = score
	e.NetPer100 = float64(score) * 100 / float64(max(1, t.World.TurnNo-t.firstTurn))
}

func (t *Tracker) credit(d pendingEvac) {
	e := &t.World.Expedition
	t.CoinsDelivered += d.coins
	t.tripScores[d.trip-1].points += 15*d.coins + 1
	if d.trip == e.Number {
		e.Evacuated++
		e.DeliveredCoins += d.coins
	}
}
func (t *Tracker) classify(m game.Mouse, prevTurn int, at time.Time, path []game.Point, recent bool) bool {
	w := &t.World
	var result *game.MoveResult
	for i := range w.Moves {
		if w.Moves[i].MouseID == m.ID {
			result = &w.Moves[i]
			break
		}
	}
	// An evacuated mouse is also off the map. Without a terminal reason,
	// alive:false alone is not evidence of a loss; query the event log.
	needsLog := result != nil && result.Alive != nil && !*result.Alive && result.Reason == ""
	if recent && t.sent.Recall && !needsLog || result != nil && (result.Reason == "dead" || result.Reason == "recalled" || result.Action == "recall" ||
		result.Reason == "trap" && result.Alive != nil && !*result.Alive) {
		w.Expedition.Losses++
		return false
	}
	if result != nil && result.Reason == "teleport" {
		return false
	}
	for _, e := range w.TrapEvents {
		if !needsLog && e.MouseID == m.ID && e.Type == "teleport" {
			return false
		}
	}
	d := pendingEvac{mouseID: m.ID, since: at, trip: w.Expedition.Number, coins: m.Pocket.Coins, turn: w.TurnNo}
	pos := m.Position
	switch {
	case result != nil && result.Position != nil:
		pos = *result.Position
		d.cell = &pos
	case prevTurn == w.TurnNo-1 && recent:
		steps := len(path)
		if result != nil && !result.Completed && result.Steps < result.Requested {
			steps = min(steps, max(0, result.Steps))
		}
		if steps > 0 {
			pos = path[steps-1]
		}
		d.cell = &pos
	}
	d.needsLog = needsLog
	if !d.needsLog && d.cell != nil && w.Grid[pos].Kind == game.ExitConfirmed {
		t.credit(d)
		return true
	}
	w.Expedition.PendingDisappearances++
	t.pending = append(t.pending, d)
	return true
}

func (t *Tracker) refreshCandidates() {
	w := &t.World
	near := func(p game.Point) bool {
		d := p.Sub(w.Estimate.Center)
		return w.Estimate.Valid && math.Hypot(float64(d[0]), float64(d[1])) <= 120
	}
	for p, base := range t.candidateBase {
		pending := slices.ContainsFunc(t.pending, func(d pendingEvac) bool { return d.cell != nil && *d.cell == p })
		if c := w.Grid[p]; c.Kind != game.ExitCandidate || !near(p) || !pending {
			if c.Kind == game.ExitCandidate {
				c.Kind = base
				w.SetCell(p, c)
			}
			delete(t.candidateBase, p)
		}
	}
	w.Candidates = w.Candidates[:0]
	for i, d := range t.pending {
		if d.cell == nil || !near(*d.cell) {
			continue
		}
		p := *d.cell
		c := w.Grid[p]
		if c.Kind == game.ExitConfirmed || c.Kind == game.Spawn || c.Kind == game.Wall {
			continue
		}
		if !d.needsLog && slices.ContainsFunc(t.pending[:i], func(other pendingEvac) bool {
			return !other.needsLog && other.turn != d.turn && other.cell != nil && *other.cell == p
		}) {
			t.confirm(p, false)
		} else if c.Kind != game.ExitCandidate {
			t.candidateBase[p] = c.Kind
			c.Kind = game.ExitCandidate
			w.SetCell(p, c)
		}
		if w.Grid[p].Kind == game.ExitCandidate && !slices.Contains(w.Candidates, p) {
			w.Candidates = append(w.Candidates, p)
		}
	}
	for i := len(t.pending) - 1; i >= 0; i-- {
		d := t.pending[i]
		if !d.needsLog && d.cell != nil && w.Grid[*d.cell].Kind == game.ExitConfirmed {
			t.finishPending(i, false)
		}
	}
	if len(w.Confirmed) > 0 {
		w.Candidates = w.ArenaExitProbes()
	}
}

func (t *Tracker) observeExitCells(cells []game.Point, sizeChanged bool) {
	if len(cells) == 0 && (!sizeChanged || len(t.nativeExitCells) == 0) {
		return
	}
	w := &t.World
	for _, p := range cells {
		if !slices.Contains(t.nativeExitCells, p) {
			t.nativeExitCells = append(t.nativeExitCells, p)
		}
		t.setConfirmed(p, game.Cell{LastSeenTurn: w.TurnNo})
	}
	lo, hi := game.ExitBounds(t.nativeExitCells)
	if center, ok := game.CenteredExit(w.MapSize(), t.nativeExitCells); ok {
		r := game.Point{game.ExitSize / 2, game.ExitSize / 2}
		lo, hi = center.Sub(r), center.Add(r)
	}
	// A cached or inferred exit can disagree with the first direct sighting.
	// Keep each earlier confirmation that still fits in the same 5x5 square.
	w.Confirmed = slices.DeleteFunc(w.Confirmed, func(p game.Point) bool {
		for axis := range 2 {
			if max(hi[axis], p[axis])-min(lo[axis], p[axis]) >= game.ExitSize {
				if slices.Contains(t.nativeExitCells, p) {
					return false
				}
				t.clearExitCell(p)
				return true
			}
		}
		return false
	})
	t.inheritedExit = false
	t.updateExitAnchor()
}

func (t *Tracker) setConfirmed(p game.Point, c game.Cell) {
	w := &t.World
	c.Kind = game.ExitConfirmed
	w.SetCell(p, c)
	delete(t.candidateBase, p)
	if i, found := slices.BinarySearchFunc(w.Confirmed, p, pointOrder); !found {
		w.Confirmed = slices.Insert(w.Confirmed, i, p)
	}
}

func (t *Tracker) updateExitAnchor() {
	w := &t.World
	if center, ok := game.CenteredExit(w.MapSize(), t.nativeExitCells); ok {
		w.Estimate.Valid, w.Estimate.Center, w.Estimate.Method = true, center, "arena size"
		return
	}
	radius := w.Estimate.Radius
	w.Estimate = knownExitAnchor(w.Confirmed, "confirmed exit")
	w.Estimate.Radius = radius
}

func (t *Tracker) confirm(p game.Point, logged bool) {
	w := &t.World
	if len(t.nativeExitCells) > 0 && w.Estimate.Method == "arena size" {
		if _, ok := game.CenteredExit(w.MapSize(), []game.Point{p}); !ok {
			return
		}
	}
	if len(w.Confirmed) > 0 {
		lo, hi := game.ExitBounds(w.Confirmed)
		for axis := range 2 {
			if max(hi[axis], p[axis])-min(lo[axis], p[axis]) >= game.ExitSize {
				if !logged || !t.inheritedExit {
					return
				}
				t.forgetInheritedExit()
				break
			}
		}
	}
	t.setConfirmed(p, w.Grid[p])
	t.updateExitAnchor()
	t.inheritedExit = false
}

func (t *Tracker) finishPending(i int, loss bool) {
	d := t.pending[i]
	e := &t.World.Expedition
	if loss {
		if d.trip <= e.Completed {
			t.tripScores[d.trip-1].losses++
		}
		if d.trip == e.Number {
			e.Losses++
		}
	} else {
		t.credit(d)
	}
	if d.trip == e.Number {
		e.PendingDisappearances--
	}
	t.pending = slices.Delete(t.pending, i, i+1)
}

var logPoint = regexp.MustCompile(`\[\s*(-?[0-9]+)(?:\s*,\s*|\s+)(-?[0-9]+)\s*\]`)

// Match the subject together with the verb so a mouse ID such as
// "delivered" is not itself mistaken for the terminal event.
var logOutcome = regexp.MustCompile(`(?:(?:mouse|мышь)\s+[a-z0-9_-]+\s+)?(died at|was killed|was crushed|(?:was |has )?evacuat[a-z]*|escaped|delivered|эваку[а-яё]*)`)
var warpDestination = regexp.MustCompile(`(?:->|\bto|телепортир[а-яё]*\s+(?:в|на))\s*$`)

func firstLogPoint(msg string, teleport bool) *game.Point {
	for _, match := range logPoint.FindAllStringSubmatchIndex(msg, -1) {
		if teleport && warpDestination.MatchString(msg[:match[0]]) {
			continue
		}
		x, errX := strconv.Atoi(msg[match[2]:match[3]])
		y, errY := strconv.Atoi(msg[match[4]:match[5]])
		if errX == nil && errY == nil {
			return &game.Point{x, y}
		}
	}
	return nil
}

// A first read of the rolling log can include a firing already observed in
// an older arena. Timestamp it against that snapshot, also during replay.
func (t *Tracker) loggedTrapTurn(when time.Time) int {
	turn := t.World.TurnNo - 1
	if !when.IsZero() {
		for i := len(t.arenaTimes) - 1; i >= 0 && !t.arenaTimes[i].at.Before(when); i-- {
			turn = t.arenaTimes[i].turn - 1
		}
	}
	return turn
}

// Only the subject of a terminal event identifies the mouse. A killer
// mentioned after "was killed" may also be one of our pending mice.
func (t *Tracker) matchLog(subject string, pos *game.Point, when time.Time) int {
	words := strings.FieldsFunc(subject, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
	victim := ""
	if j := slices.Index(words, "mouse"); j >= 0 && j+1 < len(words) {
		victim = words[j+1]
	} else if len(words) == 1 && words[0] != "mouse" {
		victim = words[0]
	}
	match := -1
	for i := len(t.pending) - 1; i >= 0; i-- {
		d := &t.pending[i]
		if !when.IsZero() && when.Before(d.since) {
			continue
		}
		id := strings.ToLower(d.mouseID)
		if victim != "" {
			if victim == id {
				return i
			}
			continue
		}
		if slices.Contains(words, id) {
			return i
		}
		if pos != nil && d.cell != nil && *pos == *d.cell {
			if match != -1 {
				match = -2
			} else {
				match = i
			}
		}
	}
	return match
}

// Confirm only evidence attributable to this mouse or its candidate cell.
// /logs may return a history containing old trips and other mice.
func (t *Tracker) ApplyLogs(logs []api.LogMessage) {
	if t.seenLogs == nil {
		return // A replay can start before the first arena snapshot.
	}
	for _, l := range logs {
		key := l.Time + "|" + l.Message
		if t.seenLogs[key] {
			continue
		}
		t.seenLogs[key] = true
		msg := strings.ToLower(l.Message)
		t.countLogEvent(msg)
		when, _ := time.Parse(time.RFC3339Nano, l.Time)
		teleport := strings.Contains(msg, "teleport") || strings.Contains(msg, "телепорт")
		pos := firstLogPoint(msg, teleport)
		fired := t.loggedTrapTurn(when)
		words := strings.Fields(msg)
		if len(words) >= 2 && words[0] == "mouse" {
			key := mouseTurn{words[1], fired}
			if p, pending := t.trapStops[key]; pending {
				switch {
				case strings.Contains(msg, "rolling ball"):
					delete(t.trapStops, key)
				case strings.Contains(msg, "hatch"):
					if pos == nil {
						pos = &p
					}
					delete(t.trapStops, key)
				}
			}
		}
		if pos != nil {
			switch {
			case teleport:
				rememberTrap(&t.World, *pos, "teleport", fired)
			case strings.Contains(msg, "hatch"), strings.Contains(msg, "люк"):
				rememberTrap(&t.World, *pos, "hatch", fired)
			}
		}
		outcome := logOutcome.FindStringSubmatchIndex(msg)
		if outcome == nil || strings.Contains(msg, "failed") || strings.Contains(msg, "not evacuat") || strings.Contains(msg, "not delivered") ||
			strings.Contains(msg, "not escape") || strings.Contains(msg, "не эваку") || strings.Contains(msg, "не удалось") {
			continue
		}
		verb := msg[outcome[2]:outcome[3]]
		loss := verb == "died at" || verb == "was killed" || verb == "was crushed"
		subject := msg[:outcome[2]]
		if subject == "" && !loss {
			subject = msg
		}
		matched := t.matchLog(subject, pos, when)
		if matched >= 0 {
			if !loss {
				if pos == nil {
					pos = t.pending[matched].cell
				}
				if pos != nil {
					t.confirm(*pos, true)
				}
			}
			t.finishPending(matched, loss)
		}
	}
	t.refreshCandidates()
	t.updateScore()
}
