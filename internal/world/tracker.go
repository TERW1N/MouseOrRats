package world

import (
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

type pendingEvac struct {
	mouseID     string
	cell        *game.Point
	needsLog    bool
	since       time.Time
	coins, trip int
	turn        int // Last frame in which this mouse was alive.
}
type tripScore struct{ points, losses int }
type arenaTime struct {
	turn                 int
	at                   time.Time
	rtt                  time.Duration
	mice                 []game.Mouse
	accepted             game.Command // Command executed between the preceding frame and this one.
	denied               []string     // Room entry refusals attributable to that command.
	losses, evacs, coins int          // Resolved outcomes of mice last alive in this arena.
}

type spawnLife struct {
	startTurn int // An individual can reappear while its teammates are still alive.
	exited    bool
}

type spawnLog struct {
	msg   string
	when  time.Time
	birth bool
}

type mouseTurn struct {
	id   string
	turn int
}

type Tracker struct {
	seedRound            string
	seedSize             [2]int
	seedCells            []game.Point
	trapStops            map[mouseTurn]game.Point
	teleportEntries      map[mouseTurn]game.Point
	enemyCaution         map[game.Point]int
	blockedSteps         map[mouseTurn]game.Point
	pendingEvacLogs      map[string]int // Arena in which this mouse was still present.
	pendingSpawnLogs     []spawnLog
	mouseLife            map[string]spawnLife
	tripStartTurn        int
	tripStartAt          time.Time
	segmentStart         int // First arena after the most recent polling gap.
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
	nextSpawnGroup       int
	prior                game.Estimate
	rim                  map[int]game.Point
	border               []game.Point
	surveyCount          int
	survey               game.Estimate
	geometryDirty        bool
	pending              []pendingEvac
	tripScores           []tripScore
	seenLogs             map[api.LogMessage]bool
	arenaTimes           []arenaTime
	firstTurn, tripTurns int
	inTrip               bool
}

// PendingDisappearances includes unresolved mice from previous trips this round.
func (t *Tracker) PendingDisappearances() int { return len(t.pending) }

func (t *Tracker) SeedExit(round string, size [2]int, cells []game.Point) bool {
	if round == "" || size[0] <= 0 || size[1] <= 0 || len(cells) == 0 {
		return false
	}
	lo, hi := game.ExitBounds(cells)
	for axis := range 2 {
		if lo[axis] < 0 || hi[axis] >= size[axis] || hi[axis]-lo[axis] >= game.ExitSize {
			return false
		}
	}
	t.seedRound, t.seedSize, t.seedCells = round, size, slices.Clone(cells)
	return true
}

func (t *Tracker) reset(s game.Snapshot, cfg game.Config) {
	var confirmed []game.Point
	if s.RoundID != "" && t.seedRound == s.RoundID && t.seedSize != [2]int{} && t.seedSize == s.MapSize() {
		confirmed = t.seedCells
	}
	slices.SortFunc(confirmed, pointOrder)
	confirmed = slices.Compact(confirmed)
	*t = Tracker{
		inheritedExit: len(confirmed) > 0, candidateBase: make(map[game.Point]game.CellKind),
		World: game.World{Grid: make(game.Grid), Loot: make(map[game.Point]game.Loot), TrapsKnown: make(map[game.Point]game.Trap),
			MouseSpawn: make(map[string]game.SpawnState), MouseSpawnGroup: make(map[string]int), MouseSpawnStart: make(map[string]game.Point),
			TempTrapCaution: make(map[game.Point]int), SpawnDoors: make(map[game.Point]game.Dir), BagBlocked: make(map[string]map[game.Point]string), Confirmed: confirmed,
			OwnSafe: make(map[game.Point]bool), EnemySafe: make(map[game.Point]bool), Visits: make(map[game.Point]int), TurnDuration: time.Duration(cfg.TurnSeconds * float64(time.Second))},
		teleportEntries: make(map[mouseTurn]game.Point), trapStops: make(map[mouseTurn]game.Point), blockedSteps: make(map[mouseTurn]game.Point),
		pendingEvacLogs: make(map[string]int), firstTurn: s.TurnNo, seenLogs: make(map[api.LogMessage]bool),
		mouseLife: make(map[string]spawnLife),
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
	t.World.LastAccepted = cmd
}

// Update requests logs for ambiguous disappearances and observed damage.
// now and end are on the same clock, also when driving the tracker from JSONL.
func (t *Tracker) Update(s game.Snapshot, now, end time.Time, cfg game.Config) bool {
	return t.UpdateTimed(s, now, end, cfg, 0)
}

// now is the response receipt on the server clock. The snapshot was taken
// between now-rtt and now. Simulator frames have exact timestamps.
func (t *Tracker) UpdateTimed(s game.Snapshot, now, end time.Time, cfg game.Config, rtt time.Duration) bool {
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
	if !at.Before(now) {
		t.arenaTimes = t.arenaTimes[:0]
		t.segmentStart = 0
	} else if prev.TurnNo+1 != s.TurnNo {
		t.segmentStart = len(t.arenaTimes)
	}
	// Keep the index, not a pointer to the last element, across move processing.
	// On arm64 Go 1.24.0 can spill a one-past-end address at a GC safe point.
	frameIndex := len(t.arenaTimes)
	t.arenaTimes = append(t.arenaTimes, arenaTime{turn: s.TurnNo, at: now, rtt: rtt, mice: s.Mice, accepted: w.LastAccepted})
	t.observeBagVisits(prev, s)
	paths := make(map[string][]game.Point)
	sent := w.LastAccepted
	recent := sent.RoundID == s.RoundID && sent.TurnNo == s.TurnNo-1
	if recent {
		for _, a := range sent.Mice {
			paths[a.ID] = a.TravelPath()
		}
	}
	var boundary []game.Point
	for _, m := range s.Moves {
		path, accepted := paths[m.MouseID]
		if m.Reason == "spawn" {
			t.arenaTimes[frameIndex].denied = append(t.arenaTimes[frameIndex].denied, m.MouseID)
		}
		t.observeMoveTrap(m, path)
		if accepted && prev.TurnNo+1 == s.TurnNo && m.Completed && (m.Alive == nil || *m.Alive) &&
			m.Steps > 0 && m.Steps == len(path) && m.Reason != "trap" && m.Reason != "teleport" {
			before, after := liveMouse(prev.Mice, m.MouseID), liveMouse(s.Mice, m.MouseID)
			if before != nil && after != nil && after.HP >= before.HP && after.Position == path[m.Steps-1] &&
				(m.Position == nil || *m.Position == after.Position) {
				for _, p := range path {
					t.safe(w.OwnSafe, p)
				}
				if before.ImmunityTurns == 0 && after.ImmunityTurns > 0 && w.MouseSpawn[m.MouseID] == game.SpawnInside {
					t.observeDoor(before.Position, path, w.MouseSpawnGroup[m.MouseID])
				}
			}
		}
		if m.Steps < 0 || m.Steps >= len(path) {
			continue
		}
		blocked := path[m.Steps]
		t.blockedSteps[mouseTurn{m.MouseID, s.TurnNo - 1}] = blocked
		switch m.Reason {
		case "spawn":
			t.observeSpawn(blocked)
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
	// Compare loot to the previous observation before clearing visible piles.
	t.updateLoot(s)
	for _, p := range s.Cells {
		c := t.observeFloor(p, s.TurnNo)
		if c.Kind == game.ExitCandidate {
			t.candidateBase[p] = game.Floor
		}
	}
	for _, m := range s.Mice {
		c := t.observeFloor(m.Position, s.TurnNo)
		w.Visits[m.Position] = s.TurnNo
		if m.ImmunityTurns > 0 && c.Kind == game.Spawn {
			// Immunity is positive proof that the mouse has left the room.
			w.SetCell(m.Position, game.Cell{Kind: game.Floor, LastSeenTurn: s.TurnNo})
			t.Spawns = slices.DeleteFunc(t.Spawns, func(p game.Point) bool { return p == m.Position })
			for i := range t.sites {
				s := &t.sites[i]
				if s.group == c.SpawnGroup {
					s.cells = slices.DeleteFunc(s.cells, func(p game.Point) bool { return p == m.Position })
				}
			}
		}
	}
	t.observeExitCells(s.EvacuationCells, sizeChanged)
	t.enemyTrails(prev, s)
	live := make(map[string]int, len(s.Mice))
	for _, m := range s.Mice {
		if m.HP > 0 {
			live[m.ID] = m.HP
		}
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
	logs := len(s.TrapEvents) > 0 || recent && sent.Recall
	survivors := 0
	for _, m := range prev.Mice {
		if m.HP <= 0 {
			continue
		}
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
	if t.inTrip && (len(live) == 0 || survivors == 0) {
		t.finishTrip(s.TurnNo)
	}
	if !t.inTrip && len(live) > 0 {
		t.startTrip(s.TurnNo, len(live))
		logs = logs || prev.RoundID == s.RoundID
	}
	t.updateMouseSpawn(len(t.arenaTimes) - 1)
	t.applyPendingSpawnLogs()
	t.updateEstimate(cfg, boundary)
	t.refreshCandidates()
	t.updateScore()
	t.updateHazards(s.TurnNo - prev.TurnNo)
	if cfg.EnableBallPathSafe {
		t.observeBallPaths()
	} else {
		w.BallTrapFree = nil
	}
	return logs || len(live) > 0 && prev.RoundID == s.RoundID && prev.TurnNo+1 < s.TurnNo
}

// Visible floor is usually already known. The same lookup supplies the
// preceding topology, spawn metadata and the observation timestamp update.
func (t *Tracker) observeFloor(p game.Point, turn int) game.Cell {
	w := &t.World
	c := w.Grid[p]
	if c.Kind == game.Unknown || c.Kind == game.Wall {
		c.Kind = game.Floor
		w.MarkNavDirty(p)
	}
	c.LastSeenTurn = turn
	w.Grid[p] = c
	return c
}

func liveMouse(mice []game.Mouse, id string) *game.Mouse {
	for i := range mice {
		if mice[i].ID == id && mice[i].HP > 0 {
			return &mice[i]
		}
	}
	return nil
}

func (t *Tracker) observeBagVisits(prev, s game.Snapshot) {
	if prev.RoundID != s.RoundID || prev.TurnNo+1 != s.TurnNo || len(s.Bags) == 0 {
		return
	}
	for _, m := range s.Mice {
		p := m.Position
		if !slices.ContainsFunc(s.Bags, func(b game.LootBag) bool { return b.Position == p }) {
			continue
		}
		before := liveMouse(prev.Mice, m.ID)
		if !t.World.Loot[p].Bag && (before == nil || before.Position == p) {
			continue // A newly observed stationary bag has no verified visit yet.
		}
		// Pickup has run for this landing. Any residue can be reconsidered
		// once this mouse has different capacity or equipment.
		t.World.BlockBag(m, p)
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
	w := &t.World
	w.NewLoot = w.NewLoot[:0]
	for p, loot := range ground {
		old, seen := w.Loot[p]
		if !seen || old.Pocket != loot.Pocket || old.Equipment != loot.Equipment || old.Bag != loot.Bag {
			w.NewLoot = append(w.NewLoot, p)
		}
		t.World.Loot[p] = loot
	}
	for _, p := range s.Cells {
		if _, present := ground[p]; !present {
			delete(w.Loot, p)
		}
	}
	for _, m := range s.Mice {
		if _, present := ground[m.Position]; !present {
			delete(w.Loot, m.Position)
		}
	}
}
func (t *Tracker) startTrip(turn, count int) {
	w := &t.World
	clear(w.MouseSpawn)
	clear(w.MouseSpawnGroup)
	clear(w.MouseSpawnStart)
	clear(t.mouseLife)
	t.tripStartTurn, t.tripStartAt, t.inTrip = turn, time.Time{}, true
	e := &w.Expedition
	e.Number++
	e.StartTurn, e.StartMice = turn, count
	e.Losses, e.Evacuated, e.DeliveredCoins, e.PendingDisappearances = 0, 0, 0, 0
	t.tripScores = append(t.tripScores, tripScore{})
}

func (t *Tracker) finishTrip(turn int) {
	e := &t.World.Expedition
	t.tripScores[e.Number-1].losses = e.Losses
	e.Completed++
	t.tripTurns += max(1, turn-e.StartTurn)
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

func (t *Tracker) recordOutcome(d pendingEvac, loss bool) {
	e := &t.World.Expedition
	i := sort.Search(len(t.arenaTimes), func(i int) bool { return t.arenaTimes[i].turn >= d.turn })
	if i < len(t.arenaTimes) && t.arenaTimes[i].turn == d.turn {
		f := &t.arenaTimes[i]
		if loss {
			f.losses++
		} else {
			f.evacs++
			f.coins += d.coins
		}
	}
	if loss {
		if d.trip <= e.Completed {
			t.tripScores[d.trip-1].losses++
		}
		if d.trip == e.Number {
			e.Losses++
		}
	} else {
		t.CoinsDelivered += d.coins
		t.tripScores[d.trip-1].points += 15*d.coins + 1
		if d.trip == e.Number {
			e.Evacuated++
			e.DeliveredCoins += d.coins
		}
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
	id := strings.ToLower(m.ID)
	evacArena, logged := t.pendingEvacLogs[id]
	delete(t.pendingEvacLogs, id)
	d := pendingEvac{mouseID: m.ID, since: at, turn: prevTurn, trip: w.Expedition.Number, coins: m.Pocket.Coins}
	if recent && w.LastAccepted.Recall && !needsLog || result != nil && (result.Reason == "dead" || result.Reason == "recalled" || result.Action == "recall" ||
		result.Reason == "trap" && result.Alive != nil && !*result.Alive) {
		t.recordOutcome(d, true)
		return false
	}
	if logged && evacArena == prevTurn {
		t.recordOutcome(d, false)
		return true
	}
	teleport := result != nil && result.Reason == "teleport" || slices.ContainsFunc(w.TrapEvents, func(e game.TrapEvent) bool {
		return e.MouseID == m.ID && e.Type == "teleport"
	})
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
	d.needsLog = needsLog || teleport
	if teleport {
		d.cell = nil // A warp destination is not an evacuation candidate.
	}
	if !d.needsLog && d.cell != nil && w.Grid[pos].Kind == game.ExitConfirmed {
		t.recordOutcome(d, false)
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
	for _, d := range t.pending {
		if d.cell == nil || !near(*d.cell) {
			continue
		}
		p := *d.cell
		c := w.Grid[p]
		if c.Kind == game.ExitConfirmed || c.Kind == game.Spawn || c.Kind == game.Wall {
			continue
		}
		if c.Kind != game.ExitCandidate {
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

func (t *Tracker) confirmLogged(p game.Point) {
	w := &t.World
	if !w.InBounds(p) {
		return
	}
	if len(t.nativeExitCells) > 0 && w.Estimate.Method == "arena size" {
		if _, ok := game.CenteredExit(w.MapSize(), []game.Point{p}); !ok {
			return
		}
	}
	if len(w.Confirmed) > 0 {
		lo, hi := game.ExitBounds(w.Confirmed)
		for axis := range 2 {
			if max(hi[axis], p[axis])-min(lo[axis], p[axis]) >= game.ExitSize {
				if !t.inheritedExit {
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
	t.recordOutcome(d, loss)
	if d.trip == e.Number {
		e.PendingDisappearances--
	}
	t.pending = slices.Delete(t.pending, i, i+1)
}

var logPoint = regexp.MustCompile(`\[\s*(-?[0-9]+)(?:\s*,\s*|\s+)(-?[0-9]+)\s*\]`)
var logSteps = regexp.MustCompile(`\(([0-9]+)/([0-9]+) steps?\)`)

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
func (t *Tracker) executedTurn(when time.Time, first int) int {
	i := t.arenaAt(when)
	if i <= first || i >= len(t.arenaTimes) {
		return -1
	}
	before, after := t.arenaTimes[i-1], t.arenaTimes[i]
	if after.turn != before.turn+1 || !when.After(before.at) || when.After(after.at.Add(-after.rtt)) {
		return -1
	}
	return before.turn
}

// Only the subject of a terminal event identifies the mouse. A killer
// mentioned after "was killed" may also be one of our pending mice.
func logSubject(subject string) (string, []string) {
	words := strings.FieldsFunc(subject, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
	victim := ""
	if j := slices.Index(words, "mouse"); j >= 0 && j+1 < len(words) {
		victim = words[j+1]
	} else if len(words) == 1 && words[0] != "mouse" {
		victim = words[0]
	}
	return victim, words
}

func (t *Tracker) matchLog(victim string, words []string, pos *game.Point, when time.Time) int {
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
		if t.seenLogs[l] {
			continue
		}
		t.seenLogs[l] = true
		msg := strings.ToLower(l.Message)
		t.countLogEvent(msg)
		when, _ := time.Parse(time.RFC3339Nano, l.Time)
		teleport := strings.Contains(msg, "teleport") || strings.Contains(msg, "телепорт")
		pos := firstLogPoint(msg, teleport)
		fired := t.executedTurn(when, 0)
		birth := strings.Contains(msg, "respawned") && strings.Contains(msg, "in respawn room")
		if birth || strings.Contains(msg, "cannot enter respawn room") || strings.Contains(msg, "spawn damage") {
			t.pendingSpawnLogs = append(t.pendingSpawnLogs, spawnLog{l.Message, when, birth})
		}
		words := strings.Fields(msg)
		if len(words) >= 2 && words[0] == "mouse" {
			key := mouseTurn{words[1], fired}
			if p, ok := t.teleportEntries[key]; ok && teleport {
				pos = &p
				delete(t.teleportEntries, key)
			}
			if p, pending := t.trapStops[key]; pending && (pos == nil || *pos == p) {
				switch {
				case strings.Contains(msg, "rolling ball"):
					if t.World.TempTrapCaution[p] == fired {
						delete(t.World.TempTrapCaution, p)
					}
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
		victim, words := logSubject(subject)
		matched := t.matchLog(victim, words, pos, when)
		// A delivery without explicit coordinates proves the outcome only.
		if where := strings.TrimSpace(msg[outcome[3]:]); strings.HasSuffix(verb, "evacuated") && strings.HasPrefix(where, "at [") {
			if exit := firstLogPoint(where, false); exit != nil {
				t.confirmLogged(*exit)
			}
		}
		if matched >= 0 {
			t.finishPending(matched, loss)
		} else if !loss && victim != "" {
			t.bufferEvacuation(victim, when)
		}
	}
	t.applyPendingSpawnLogs()
	t.refreshCandidates()
	t.updateScore()
}

func (t *Tracker) bufferEvacuation(id string, when time.Time) {
	last := len(t.arenaTimes) - 1
	earliest := t.World.ObservedAt.Add(-t.arenaTimes[last].rtt)
	if last > t.segmentStart {
		// The event and the still-visible mouse can belong to the same
		// tick. Only include the previous interval for this same live ID.
		prev := t.arenaTimes[last-1]
		if slices.ContainsFunc(prev.mice, func(m game.Mouse) bool { return m.HP > 0 && strings.EqualFold(m.ID, id) }) {
			earliest = prev.at
		}
	}
	if !when.IsZero() && when.Before(earliest) {
		return
	}
	for _, m := range t.World.Mice {
		if m.HP > 0 && strings.EqualFold(m.ID, id) {
			t.pendingEvacLogs[id] = t.World.TurnNo
			return
		}
	}
}

func (t *Tracker) applyPendingSpawnLogs() {
	if len(t.pendingSpawnLogs) == 0 {
		return
	}
	slices.SortStableFunc(t.pendingSpawnLogs, func(a, b spawnLog) int { return a.when.Compare(b.when) })
	// The rolling log can be received in either order. Establish the birth
	// before applying any status changes for a potentially reused UUID.
	for _, l := range t.pendingSpawnLogs {
		if l.birth && !l.when.After(t.World.ObservedAt) {
			t.applyRespawn(l)
		}
	}
	pending := t.pendingSpawnLogs[:0]
	for _, l := range t.pendingSpawnLogs {
		if l.when.After(t.World.ObservedAt) || !l.birth && !t.applySpawnLog(l) {
			pending = append(pending, l)
		}
	}
	t.pendingSpawnLogs = pending
}

// The first receipt on or after a server timestamp. Unlike trap cooldowns,
// a squad birth can be attributed to the interval across a polling gap.
func (t *Tracker) arenaAt(when time.Time) int {
	return sort.Search(len(t.arenaTimes), func(i int) bool { return !t.arenaTimes[i].at.Before(when) })
}

func (t *Tracker) applyRespawn(l spawnLog) {
	if !t.inTrip || l.when.IsZero() || !l.when.After(t.tripStartAt) {
		return
	}
	i := t.arenaAt(l.when)
	if i == 0 || i == len(t.arenaTimes) {
		return // No observed lower bound on the birth of this cohort.
	}
	f := &t.arenaTimes[i]
	before := &t.arenaTimes[i-1]
	if f.turn < t.tripStartTurn || len(f.mice) == 0 {
		return
	}
	if f.turn > before.turn+1 && f.turn > t.tripStartTurn {
		// Every surviving UUID might be reused. Rebuild only the spawn
		// observations since birth, including exits seen before this log arrived.
		count := 0
		for _, m := range f.mice {
			if m.HP > 0 {
				count++
			}
		}
		if count == 0 {
			return
		}
		t.startTripAfterGap(i, count)
		for k := i; k < len(t.arenaTimes); k++ {
			t.updateMouseSpawn(k)
		}
	} else if f.turn != t.tripStartTurn && before.turn != t.tripStartTurn {
		return
	}
	if !t.tripStartAt.IsZero() {
		return // Another copy of the birth cannot move its clock boundary.
	}
	t.tripStartAt = l.when
	if before.turn == t.tripStartTurn {
		i--
	}
	var cohort []game.Mouse
	for _, m := range t.arenaTimes[i].mice {
		if freshMouse(m) && (t.World.MapSize() == [2]int{} || t.onRim(m.Position)) {
			if !t.currentSpawnLife(m.ID, i) {
				m.ID = "" // A later life must keep its own birth cell.
			}
			cohort = append(cohort, m)
		}
	}
	t.confirmCohort(cohort)
	for _, m := range cohort {
		if m.ID != "" {
			t.updateOccupancy(m.ID, m.Position, i)
		}
	}
}

// A delayed birth may arrive after a delivery or loss from the new trip.
// Split on the arena where the mouse last lived, even for unresolved outcomes.
func (t *Tracker) startTripAfterGap(index, count int) {
	turn := t.arenaTimes[index].turn
	e := &t.World.Expedition
	losses, evacs, coins := 0, 0, 0
	for _, f := range t.arenaTimes[index:] {
		losses += f.losses
		evacs += f.evacs
		coins += f.coins
	}
	points := 15*coins + evacs
	t.tripScores[e.Number-1].points -= points
	e.Losses -= losses
	t.finishTrip(turn)
	t.startTrip(turn, count)
	t.tripScores[e.Number-1].points = points
	e.Losses, e.Evacuated, e.DeliveredCoins = losses, evacs, coins
	for i := range t.pending {
		if d := &t.pending[i]; d.turn >= turn && d.trip == e.Number-1 {
			d.trip = e.Number
			e.PendingDisappearances++
		}
	}
}

func (t *Tracker) currentSpawnLife(id string, index int) bool {
	return t.mouseLife[id].startTurn <= t.arenaTimes[index].turn &&
		slices.ContainsFunc(t.World.Mice, func(m game.Mouse) bool { return m.ID == id && m.HP > 0 })
}

func (t *Tracker) confirmOccupancy(id string, p game.Point, index int) {
	if !t.currentSpawnLife(id, index) {
		t.observeSpawn(p)
		return
	}
	t.confirmRoom(id, p)
	t.updateOccupancy(id, p, index)
}

func (t *Tracker) updateOccupancy(id string, p game.Point, index int) {
	w := &t.World
	if t.mouseLife[id].exited || w.Grid[p].Kind != game.Spawn {
		return
	}
	for _, f := range t.arenaTimes[index:] {
		for _, m := range f.mice {
			if m.ID == id && m.HP > 0 && (m.ImmunityTurns > 0 || m.Position.Dist(p) > 12) {
				t.leftRoom(id)
				return
			}
		}
	}
	w.MouseSpawn[id] = game.SpawnInside
}

// Locate an action in the current life. A block needs an exact turn or an
// authoritative birth timestamp. Damage at birth may fall one action earlier.
// retry is true when a later birth report could resolve the timestamp.
func (t *Tracker) spawnEventFrame(id string, turn int, when time.Time, blocked bool) (index int, retry bool) {
	if !t.inTrip || !when.IsZero() && when.Before(t.tripStartAt) {
		return -1, false
	}
	birth := max(t.tripStartTurn, t.mouseLife[id].startTurn)
	segment := t.arenaTimes[t.segmentStart]
	if turn >= birth {
		return t.segmentStart + turn - segment.turn, false
	}
	if when.IsZero() || turn >= 0 && (blocked || turn < birth-1) {
		return -1, false
	}
	i := t.arenaAt(when)
	if i == len(t.arenaTimes) || t.arenaTimes[i].turn < birth || i == 0 && when.Before(t.arenaTimes[0].at) {
		return -1, false
	}
	if birth > t.tripStartTurn && t.arenaTimes[i].turn == birth && when.Before(t.arenaTimes[i].at) {
		return -1, false // The squad birth predates this individual return.
	}
	if segment.turn > birth && when.Before(segment.at) {
		return -1, t.segmentStart > 0 && when.After(t.arenaTimes[t.segmentStart-1].at)
	}
	if t.tripStartAt.IsZero() {
		return -1, true
	}
	return i, false
}

// Return false only when a later birth report or arena can resolve the line.
func (t *Tracker) applySpawnLog(l spawnLog) bool {
	words := strings.Fields(l.msg)
	if len(words) < 2 || !strings.EqualFold(words[0], "mouse") {
		return true
	}
	id, msg := words[1], strings.ToLower(l.msg)
	pos := firstLogPoint(msg, false)
	blocked := strings.Contains(msg, "cannot enter respawn room")
	turn := t.executedTurn(l.when, t.segmentStart)
	if blocked && l.when.IsZero() && len(t.arenaTimes)-t.segmentStart >= 2 && pos != nil {
		// Legacy timestamp-free reports require a matching authoritative stop.
		for _, m := range t.World.Moves {
			if m.MouseID == id && m.Position != nil && *m.Position == *pos && m.Steps < m.Requested {
				turn = t.World.TurnNo - 1
				break
			}
		}
	}
	if blocked && turn >= 0 {
		index := t.segmentStart + turn - t.arenaTimes[t.segmentStart].turn
		t.observeBlockedRoom(id, msg, pos, turn, t.arenaTimes[index+1].accepted)
	}
	index, retry := t.spawnEventFrame(id, turn, l.when, blocked)
	if index < 0 {
		return !retry
	}
	if blocked {
		t.leftRoom(id)
		after := min(index+1, len(t.arenaTimes)-1)
		if turn < 0 {
			after = index
		}
		t.arenaTimes[after].denied = append(t.arenaTimes[after].denied, id)
		return true
	}
	if strings.Contains(msg, "spawn damage") {
		if pos == nil {
			for _, m := range t.arenaTimes[index].mice {
				if m.ID == id {
					pos = &m.Position
					break
				}
			}
			// With no exact action turn, a coordinate-free line can only
			// identify stationary occupancy across the uncertain interval.
			if turn < 0 && (index == 0 || pos == nil || !slices.ContainsFunc(t.arenaTimes[index-1].mice,
				func(m game.Mouse) bool { return m.ID == id && m.Position == *pos })) {
				return true
			}
		}
		if pos != nil {
			t.confirmOccupancy(id, *pos, index)
		}
	}
	return true
}

func (t *Tracker) observeBlockedRoom(id, msg string, pos *game.Point, turn int, cmd game.Command) {
	if match := logSteps.FindStringSubmatch(msg); match != nil {
		steps, stepErr := strconv.Atoi(match[1])
		requested, countErr := strconv.Atoi(match[2])
		if stepErr != nil || countErr != nil || cmd.RoundID != t.World.RoundID || cmd.TurnNo != turn {
			return
		}
		for _, a := range cmd.Mice {
			path := a.TravelPath()
			if a.ID == id && (len(a.Path) == requested || len(path) == requested) && steps < len(path) &&
				(steps == 0 || pos == nil || *pos == path[steps-1]) {
				t.observeSpawn(path[steps])
				return
			}
		}
	} else if p, ok := t.blockedSteps[mouseTurn{id, turn}]; ok {
		t.observeSpawn(p)
	}
}
