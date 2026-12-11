package sim

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
)

type observed struct {
	open  bool
	loose game.Inventory
	bags  []game.LootBag
}

// Overlay is immutable after loading and may be shared by tournament workers.
// It is evidence for a hybrid simulation, not an exact server board or inventory.
// Keep an ordered coordinate index so applying observations never depends on map order.
type Overlay struct {
	cells      map[point]observed
	order      []point
	traps      map[point]string
	trapOrder  []point
	ballFrames [][]game.VisibleTrap
	cutoff     bool
}

func (o *Overlay) known(p point) bool {
	if o == nil {
		return false
	}
	_, ok := o.cells[p]
	return ok
}
func (o *Overlay) set(p point, c observed) {
	if !o.known(p) {
		o.order = append(o.order, p)
	}
	o.cells[p] = c
}
func (o *Overlay) trap(p point, kind string) {
	if kind != "hatch" && kind != "teleport" {
		return
	}
	if _, ok := o.traps[p]; !ok {
		o.trapOrder = append(o.trapOrder, p)
	}
	o.traps[p] = kind
}

var logTrap = regexp.MustCompile(`(teleported|fell into a hatch at)\s+\[\s*(-?\d+)[,\s]+(-?\d+)\s*\]`)

// OverlayOptions selects a full, opaque round ID and optionally limits evidence
// to the end of ThroughTurn (inclusive). Turn zero is valid. Without a cutoff,
// ThroughTurn is ignored.
type OverlayOptions struct {
	RoundID     string
	ThroughTurn int
	UseCutoff   bool
}

func newOverlay(cutoff bool) *Overlay {
	return &Overlay{cells: make(map[point]observed), traps: make(map[point]string), cutoff: cutoff}
}

// ReadOverlay loads the historical whole-recording hybrid. Use
// ReadOverlayWithOptions with UseCutoff for a causal prefix instead.
func ReadOverlay(in io.Reader) (*Overlay, error) {
	o := newOverlay(false)
	round := ""
	err := record.Read(in, func(e record.Entry) error {
		if !e.OK() {
			return nil
		}
		switch e.Kind {
		case "arena":
			var s game.Snapshot
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return err
			}
			if s.RoundID == "" {
				return fmt.Errorf("arena without roundId")
			}
			if round != "" && round != s.RoundID {
				return fmt.Errorf("hybrid map contains multiple rounds")
			}
			round = s.RoundID
			o.observeArena(s)
		case "logs":
			return o.observeLogs(e.RawResp)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if round == "" {
		return nil, fmt.Errorf("no successful arena frames")
	}
	o.sort()
	return o, nil
}

var errOverlayPrefixEnd = errors.New("end of overlay prefix")

// ReadOverlayWithOptions reads one contiguous capture. If RoundID is empty,
// cutoff mode selects the first successful arena's round. Other rounds before
// that capture are skipped; its first successful arena with a different ID
// ends it. Passing zero options is equivalent to ReadOverlay.
//
// Cutoff mode stops at the first selected arena above ThroughTurn in file
// order (or when the recorded exchange clock reaches the conservative end
// bound for ThroughTurn). Later entries cannot re-open the prefix by reusing
// an old turn number. Logs are accepted only after a matching arena and only
// when receipt was provably before that turn's end. A log message's event
// timestamp is on the server clock and cannot make a late poll causal.
// Missing arena turns and unobserved cells are not inferred.
func ReadOverlayWithOptions(in io.Reader, opts OverlayOptions) (*Overlay, error) {
	if !opts.UseCutoff && opts.RoundID == "" {
		return ReadOverlay(in)
	}
	if opts.UseCutoff && opts.ThroughTurn < 0 {
		return nil, fmt.Errorf("overlay cutoff turn must be non-negative")
	}

	o := newOverlay(opts.UseCutoff)
	round := opts.RoundID
	haveArena, turn := false, 0
	var deadline time.Time
	err := readTimedOverlayEntries(in, func(e timedOverlayEntry) error {
		if !e.OK() {
			return nil
		}
		received, timed := e.receivedAt()
		if opts.UseCutoff && haveArena && turn == opts.ThroughTurn && e.RoundID == round &&
			(e.Kind == "arena" || e.Kind == "logs") && timed && !deadline.IsZero() && !received.Before(deadline) {
			return errOverlayPrefixEnd
		}
		switch e.Kind {
		case "arena":
			if e.RoundID != "" && round != "" && e.RoundID != round {
				if haveArena {
					return errOverlayPrefixEnd
				}
				return nil
			}
			// Use the recorder envelope to avoid inspecting unrelated/new arena
			// payloads. The legacy envelope-less case is attributed by the body.
			if opts.UseCutoff && e.RoundID != "" && e.Turn != nil && *e.Turn > opts.ThroughTurn {
				return errOverlayPrefixEnd
			}
			var frame struct {
				RoundID    string  `json:"roundId"`
				TurnNo     *int    `json:"turnNo"`
				NextTurnIn float64 `json:"nextTurnIn"`
			}
			if err := json.Unmarshal(e.RawResp, &frame); err != nil {
				return err
			}
			if frame.RoundID == "" {
				return fmt.Errorf("arena without roundId")
			}
			if e.RoundID != "" && e.RoundID != frame.RoundID {
				return fmt.Errorf("arena roundId mismatch: envelope %q, body %q", e.RoundID, frame.RoundID)
			}
			if round != "" && frame.RoundID != round {
				if haveArena {
					return errOverlayPrefixEnd
				}
				return nil
			}
			if frame.TurnNo == nil || *frame.TurnNo < 0 {
				return fmt.Errorf("arena missing a valid turnNo")
			}
			n := *frame.TurnNo
			if e.Turn != nil && *e.Turn != n {
				return fmt.Errorf("arena turnNo mismatch: envelope %d, body %d", *e.Turn, n)
			}
			if opts.UseCutoff {
				if n > opts.ThroughTurn {
					return errOverlayPrefixEnd
				}
				if haveArena && n < turn {
					return nil
				}
				end := overlayTurnEnd(e.TS, frame.NextTurnIn)
				if haveArena && n == turn && !deadline.IsZero() {
					// Repeated arena polls cannot extend the clock bound.
					if n == opts.ThroughTurn && !timed {
						return nil
					}
					if end.IsZero() || deadline.Before(end) {
						end = deadline
					}
				}
				// The payload labels its own turn, but don't take a frame
				// whose measured receipt was outside the conservative bound.
				if timed && !end.IsZero() && !received.Before(end) {
					return nil
				}
				deadline = end
			}

			var s game.Snapshot
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return err
			}
			round, haveArena, turn = s.RoundID, true, n
			o.observeArena(s)
		case "logs":
			if !haveArena || e.RoundID != round {
				return nil
			}
			if opts.UseCutoff {
				if e.Turn == nil || *e.Turn != turn || !timed || deadline.IsZero() || !received.Before(deadline) {
					return nil
				}
			}
			return o.observeLogs(e.RawResp)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errOverlayPrefixEnd) {
		return nil, err
	}
	if !haveArena {
		what := "no successful arena frames"
		if opts.RoundID != "" {
			what += fmt.Sprintf(" for round %q", opts.RoundID)
		}
		if opts.UseCutoff {
			what += fmt.Sprintf(" through turn %d", opts.ThroughTurn)
		}
		return nil, errors.New(what)
	}
	o.sort()
	return o, nil
}

func overlayDuration(value float64, unit time.Duration) (time.Duration, bool) {
	ns := value * float64(unit)
	if !(ns >= 0 && ns < 1<<63) {
		return 0, false
	}
	return time.Duration(ns), true
}

// TS is the request start. The countdown is sampled by the server after
// that instant, so using TS (rather than response time) is conservative
// without needing to align the server and recording clocks.
func overlayTurnEnd(at time.Time, next float64) time.Time {
	d, ok := overlayDuration(next, time.Second)
	if !ok || d == 0 || at.IsZero() {
		return time.Time{}
	}
	return at.Add(d)
}

// The legacy record reader collapses absent metadata to zero. Cutoff must
// distinguish unknown latency from explicit zero (e.g. a simulator record).
type timedOverlayEntry struct {
	record.Entry
	Turn    *int     `json:"turnNo"`
	Latency *float64 `json:"latencyMs"`
}

func (e timedOverlayEntry) receivedAt() (time.Time, bool) {
	if e.Latency == nil || e.TS.IsZero() {
		return time.Time{}, false
	}
	d, ok := overlayDuration(*e.Latency, time.Millisecond)
	if !ok {
		return time.Time{}, false
	}
	return e.TS.Add(d), true
}

func readTimedOverlayEntries(in io.Reader, visit func(timedOverlayEntry) error) error {
	br := bufio.NewReader(in)
	for line := 1; ; line++ {
		b, err := br.ReadBytes('\n')
		if len(b) > 0 {
			var e timedOverlayEntry
			if parse := json.Unmarshal(b, &e); parse != nil {
				return fmt.Errorf("JSONL line %d: %w", line, parse)
			}
			if visitErr := visit(e); visitErr != nil {
				return fmt.Errorf("JSONL line %d: %w", line, visitErr)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (o *Overlay) sort() {
	slices.SortFunc(o.order, comparePoint)
	slices.SortFunc(o.trapOrder, comparePoint)
}

func (o *Overlay) observeArena(s game.Snapshot) {
	for _, p := range s.Walls {
		o.set(p, observed{})
	}
	fresh := make(map[point]bool, len(s.Cells))
	floor := func(p point) observed {
		if !fresh[p] {
			fresh[p] = true
			o.set(p, observed{open: true})
		}
		return o.cells[p]
	}
	for _, p := range s.Cells {
		floor(p)
	}
	for _, p := range s.EvacuationCells {
		floor(p)
	}
	for _, m := range s.Mice {
		floor(m.Position)
	}
	for _, kind := range []struct {
		k  string
		ps []game.LootStack
	}{{"coins", s.Coins}, {"cheese", s.Cheese}} {
		for _, v := range kind.ps {
			p := point{v[0], v[1]}
			c := floor(p)
			if kind.k == "coins" {
				c.loose.Coins += v[2]
			} else {
				c.loose.Cheese += v[2]
			}
			o.set(p, c)
		}
	}
	for slot, ps := range [][]point{s.Boots, s.Belts, s.Armors, s.Caps} {
		for _, p := range ps {
			c := floor(p)
			slots := [4]*int{&c.loose.Boots, &c.loose.Belt, &c.loose.Armor, &c.loose.Cap}
			*slots[slot]++
			o.set(p, c)
		}
	}
	for _, b := range s.Bags {
		p := b.Position
		c := floor(p)
		c.bags = append(c.bags, b)
		o.set(p, c)
	}
	for _, t := range s.TrapEvents {
		o.trap(t.Position, t.Type)
	}
	var balls []game.VisibleTrap
	for _, t := range s.Traps {
		if t.Type == "ball" {
			floor(t.Position)
			balls = append(balls, t)
		} else {
			o.trap(t.Position, t.Type)
		}
	}
	if len(balls) > 0 {
		o.ballFrames = append(o.ballFrames, balls)
	}
}

func (o *Overlay) observeLogs(raw json.RawMessage) error {
	var logs []api.LogMessage
	if err := json.Unmarshal(raw, &logs); err != nil {
		return err
	}
	for _, l := range logs {
		m := logTrap.FindStringSubmatch(l.Message)
		if m == nil {
			continue
		}
		x, err := strconv.Atoi(m[2])
		if err != nil {
			return err
		}
		y, err := strconv.Atoi(m[3])
		if err != nil {
			return err
		}
		kind := "hatch"
		if m[1] == "teleported" {
			kind = "teleport"
		}
		o.trap(point{x, y}, kind)
	}
	return nil
}

func comparePoint(a, b point) int {
	if a[1] != b[1] {
		return a[1] - b[1]
	}
	return a[0] - b[0]
}
func (o *Overlay) applyGeometry(a *arena) error {
	if o == nil {
		return nil
	}
	for _, p := range o.order {
		c := o.cells[p]
		if !a.inside(p) {
			if c.open {
				return fmt.Errorf("observed floor %v outside diameter %d", p, a.size)
			}
			continue
		}
		if !c.open && a.exit(p) {
			return fmt.Errorf("observed wall %v inside exit", p)
		}
		a.floor[a.index(p)] = c.open
	}
	for _, p := range o.trapOrder {
		if !a.inside(p) {
			return fmt.Errorf("observed trap %v outside arena", p)
		}
		if !o.known(p) {
			a.carve(p)
		}
	}
	return nil
}
func (o *Overlay) applyItems(a *arena, r *rand.Rand) {
	if o == nil {
		return
	}
	for _, p := range o.order {
		c := o.cells[p]
		delete(a.loose, p)
		delete(a.bags, p)
		if c.loose != (game.Inventory{}) {
			a.loose[p] = c.loose
		}
		for _, b := range c.bags {
			bagItem := bag{owner: -1, Inventory: game.Inventory{Pocket: game.Pocket{Coins: b.Coins, Cheese: b.Cheese}, Equipment: game.Equipment{Boots: b.Boots, Belt: b.Belt, Armor: b.Armor}}}
			if o.cutoff {
				bagItem.Cap = b.Cap
				if bagItem.Inventory == (game.Inventory{}) {
					// All-zero is the wire representation of a hidden bag.
					// Preserve the sighting in Overlay, but the simulator has
					// no unknown-inventory state: do not seed a concrete bag.
					continue
				}
			} else if bagItem.Inventory == (game.Inventory{}) {
				bagItem = gearBag(r)
			}
			a.bags[p] = append(a.bags[p], bagItem)
		}
	}
	for _, p := range o.trapOrder {
		if a.open(p) {
			a.traps[p] = game.Trap{Type: o.traps[p]}
		}
	}
	o.applyBalls(a)
}

// All sightings along the same uninterrupted line of travel can belong to a
// single ball. Keep the latest group actually seen together in each lane.
type lane struct {
	start    point
	vertical bool
}

func ballLane(a *arena, p point, dir game.Dir) lane {
	vertical := dir == game.Up || dir == game.Down
	d := point{-1, 0}
	if vertical {
		d = point{0, -1}
	}
	for a.open(p.Add(d)) {
		p = p.Add(d)
	}
	return lane{p, vertical}
}
func (o *Overlay) applyBalls(a *arena) {
	latest := make(map[lane][]game.VisibleTrap)
	var order []lane
	for _, frame := range o.ballFrames {
		fresh := make(map[lane]bool)
		for _, b := range frame {
			if !a.open(b.Position) {
				continue
			}
			k := ballLane(a, b.Position, b.Facing)
			if !fresh[k] {
				if _, ok := latest[k]; !ok {
					order = append(order, k)
				}
				latest[k] = latest[k][:0]
				fresh[k] = true
			}
			latest[k] = append(latest[k], b)
		}
	}
	a.balls = slices.DeleteFunc(a.balls, func(b ball) bool {
		if o.known(b.pos) {
			return true
		}
		_, observedLane := latest[ballLane(a, b.pos, b.facing)]
		return observedLane
	})
	for _, k := range order {
		for _, b := range latest[k] {
			again := 0
			if !b.Active {
				again = 2
			}
			a.balls = append(a.balls, ball{b.Position, b.Facing, again})
		}
	}
}

func (o *Overlay) nearHazard(mid point, roomCell func(int, int) point) bool {
	if o == nil {
		return false
	}
	near := func(p point) bool {
		if sq(mid.Sub(p)) > 22*22 {
			return false
		}
		for depth := -1; depth <= 0; depth++ {
			for lane := -1; lane <= 1; lane++ {
				if sq(roomCell(depth, lane).Sub(p)) <= 19*19 {
					return true
				}
			}
		}
		return false
	}
	for _, p := range o.trapOrder {
		if near(p) {
			return true
		}
	}
	for _, frame := range o.ballFrames {
		for _, b := range frame {
			if near(b.Position) {
				return true
			}
		}
	}
	return false
}

// An observed wall may separate a generated corridor from the exit. Repair
// only undiscovered cells, preserving the sealed sides of every spawn room.
// Rivals receive a single final distance field after these repairs.
func (o *Overlay) connectRooms(a *arena) error {
	reached := make([]bool, len(a.floor))
	queue := make([]int, 0, len(a.floor)/2)
	flood := func(start point) {
		i := a.index(start)
		reached[i] = true
		queue = append(queue[:0], i)
		for h := 0; h < len(queue); h++ {
			p := a.pos(queue[h])
			for _, d := range game.Directions {
				q := p.Add(d.Delta())
				if !a.open(q) {
					continue
				}
				j := a.index(q)
				if !reached[j] {
					reached[j] = true
					queue = append(queue, j)
				}
			}
		}
	}
	flood(a.center)
	var locked []bool
	var parent []int32
	for _, r := range a.rooms {
		start := a.index(r.door)
		if reached[start] {
			continue
		}
		if locked == nil {
			locked = make([]bool, len(a.floor))
			parent = make([]int32, len(a.floor))
			for _, room := range a.rooms {
				for _, p := range room.cells {
					for _, d := range game.Directions {
						q := p.Add(d.Delta())
						if !a.open(q) {
							locked[a.index(q)] = true
						}
					}
				}
			}
		}
		clear(parent)
		parent[start] = -1
		queue = append(queue[:0], start)
		join := -1
		for h := 0; h < len(queue) && join < 0; h++ {
			i := queue[h]
			for _, d := range game.Directions {
				q := a.pos(i).Add(d.Delta())
				if !a.inside(q) {
					continue
				}
				j := a.index(q)
				if parent[j] != 0 || !a.floor[j] && (locked[j] || o.known(q)) {
					continue
				}
				parent[j] = int32(i + 1)
				if reached[j] {
					join = j
					break
				}
				queue = append(queue, j)
			}
		}
		if join < 0 {
			return fmt.Errorf("observed walls enclose spawn at %v", r.door)
		}
		for i := join; i != start; i = int(parent[i]) - 1 {
			a.floor[i] = true
		}
		flood(r.door)
	}
	return nil
}
