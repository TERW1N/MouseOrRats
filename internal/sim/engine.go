package sim

import (
	"crypto/sha256"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/world"
)

type Rules struct {
	// Walking and dash movement before equipment, boost and the strike cell.
	// Nonpositive values preserve the original 5/8 limits.
	BaseSpeed int
	BaseDash  int
	// First external observation after leaving a room; zero selects the profile default.
	SpawnImmunity        int
	BallHitsStationary   bool
	BallDisarmTurns      int
	OmitStaticTrapEvents bool
	PartialBagPickup     bool
	DashHitsDashedTarget bool
}

func DefaultRules() Rules {
	return Rules{BallHitsStationary: true, BallDisarmTurns: 5, OmitStaticTrapEvents: true, PartialBagPickup: true}
}

const tick = 1500 * time.Millisecond

func virtualTime(turn int) time.Time { return time.Unix(0, 0).UTC().Add(time.Duration(turn) * tick) }

type Stats struct {
	Name                                                                                              string
	Score, Kills, Steps, Evacuated, PickedCoins, DeliveredCoins, Trips, TripTurns, Invalid, WallStops int
	Losses                                                                                            world.LossEvents
	FirstExitTurn                                                                                     int     `json:",omitempty"`
	Explored                                                                                          int     `json:",omitempty"`
	EnemyLossesLow                                                                                    int     `json:",omitempty"`
	EnemyLossesHigh                                                                                   int     `json:",omitempty"`
	MinDist                                                                                           float64 `json:",omitempty"`

	Finals   *FinalsMetrics `json:",omitempty"`
	Triggers *TrapTriggers  `json:",omitempty"`
}

// TrapTriggers counts contacts, including cap absorption and nonlethal hits.
type TrapTriggers struct{ Hatch, Teleport, Ball int }

func (s Stats) lost() int { l := s.Losses; return l.Hatch + l.Ball + l.Enemy + l.Spawn + l.Recall }

type team struct {
	Stats
	respawnRNG, teleportRNG  *rand.Rand
	start, tripLoss, respawn int
	moves                    []game.MoveResult
	events                   []game.TrapEvent
	logs                     []api.LogMessage
	explored                 []bool
	minDistSquared           int
}
type unit struct {
	game.Mouse
	team   int
	live   bool
	walked []point
}
type intent struct {
	a                                  game.MouseAction
	start                              point
	facing                             game.Dir
	active, stopped, dashed, leftSpawn bool
	target                             int
	action, reason                     string
	steps                              int
	spawnBlock                         point
	path, trace                        []point
}
type Engine struct {
	board                    *arena
	rules                    Rules
	turn, last, our          int
	squadSize                int
	roundID                  string
	teams                    []team
	units                    []unit
	occ                      map[point]int
	ids                      map[string]int
	views                    map[viewKey][]point
	initialSpawns, resources *rand.Rand
	pending                  [3]int
	ballForecast             ballForecast
	freeRooms                []int
	freeTurn                 int
}

// NewEngine starts one seeded round. Team indices match the CLI order: our
// bots first and then the profile's rival archetypes. Step accepts one
// command per team in the same order, with IDs and turn from Snapshot.
func NewEngine(o Options, ourTeams int, overlay *Overlay) (*Engine, error) {
	if err := o.validate(ourTeams); err != nil {
		return nil, err
	}
	a, err := generateProfile(o.Diameter, o.Teams, o.Seed, o.Densities, overlay, o.Profile)
	if err != nil {
		return nil, err
	}
	return newEngine(a, o.Seed, o.Turns, profileTeamNames(o, ourTeams), ourTeams, o.Rules), nil
}

func newEngine(a *arena, seed int64, turns int, names []string, our int, rules Rules) *Engine {
	width := squad
	if a.seven {
		width = 7
		if rules.SpawnImmunity == 0 {
			rules.SpawnImmunity = 7
		}
	}
	e := &Engine{board: a, squadSize: width, turn: 1, last: turns, roundID: fmt.Sprintf("sim-%d", seed), our: our, rules: rules,
		teams: make([]team, len(names)), units: make([]unit, width*len(names)), occ: make(map[point]int), ids: make(map[string]int), views: make(map[viewKey][]point),
		initialSpawns: stream(seed, 5), resources: stream(seed, 7)}
	for i, name := range names {
		e.teams[i].Name = name
		if a.finals {
			e.teams[i].Finals = new(FinalsMetrics)
		}
		if a.real != nil {
			e.teams[i].Triggers = new(TrapTriggers)
		}
		if a.hard {
			e.teams[i].MinDist = -1
			e.teams[i].minDistSquared = -1
		}
		e.teams[i].respawnRNG = stream(seed, 10000+2*uint64(i))
		e.teams[i].teleportRNG = stream(seed, 10001+2*uint64(i))
		e.spawnTeam(i, 1)
	}
	return e
}

func (e *Engine) roster(ti int) []unit {
	return e.units[ti*e.squadSize : (ti+1)*e.squadSize]
}

func (e *Engine) baseSpeed() int {
	if e.rules.BaseSpeed <= 0 {
		return 5
	}
	return e.rules.BaseSpeed
}

func (e *Engine) baseDash() int {
	if e.rules.BaseDash <= 0 {
		return 8
	}
	return e.rules.BaseDash
}

func (e *Engine) spawnTeam(ti, turn int) {
	var free []int
	// A wave of real-profile respawns samples rooms without replacement.
	// Scan the perimeter once per wave, preserving legacy draw order elsewhere.
	if e.board.real != nil && e.freeTurn == turn {
		free = e.freeRooms
	} else {
		for j, r := range e.board.rooms {
			empty := true
			for _, p := range r.spawnCells() {
				if _, used := e.occ[p]; used {
					empty = false
					break
				}
			}
			if empty {
				free = append(free, j)
			}
		}
	}
	if len(free) == 0 {
		return
	}
	rng := e.teams[ti].respawnRNG
	if turn == 1 {
		rng = e.initialSpawns
	}
	k := rng.IntN(len(free))
	r := e.board.rooms[free[k]]
	if e.board.real != nil {
		free[k] = free[len(free)-1]
		e.freeRooms, e.freeTurn = free[:len(free)-1], turn
	}
	cells := r.placementCells()
	if e.board.hard {
		cells = slices.Clone(cells)
	}
	rng.Shuffle(len(cells), func(i, j int) { cells[i], cells[j] = cells[j], cells[i] })
	t := &e.teams[ti]
	t.start, t.respawn, t.tripLoss = turn, 0, 0
	for j := range e.squadSize {
		i := ti*e.squadSize + j
		var id string
		if e.board.hard {
			id = e.units[i].ID
			if id == "" {
				id = mouseUUID(e.roundID, i)
			}
		} else {
			id = fmt.Sprintf("%s-%04d-%d", t.Name, t.Trips+1, j)
		}
		delete(e.ids, e.units[i].ID)
		e.units[i] = unit{Mouse: game.Mouse{ID: id, Position: cells[j], Facing: game.Up, HP: 100, Speed: e.baseSpeed()}, team: ti, live: true}
		e.ids[id] = i
		e.occ[cells[j]] = i
	}
	if e.board.hard && turn > 1 {
		e.logTeam(t, "no mice left in the maze — respawned %d in respawn room %d", e.squadSize, e.board.spawn(cells[0]))
	}
}

// Derive stable version-4-shaped IDs without consuming any simulation RNG.
func mouseUUID(roundID string, slot int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/mouse/%d", roundID, slot)))
	h[6] = h[6]&0x0f | 0x40
	h[8] = h[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

func (e *Engine) recordHardPosition(t *team, p point) {
	d := sq(p.Sub(e.board.center))
	if t.minDistSquared < 0 || d < t.minDistSquared {
		t.minDistSquared, t.MinDist = d, math.Sqrt(float64(d))
	}
}

// Measure the same beginning-of-turn poses available in live arena logs,
// not hidden route intermediates or a casualty's final position. Count only
// map cells supplied by the strategy's FoV (including walls).
func (e *Engine) recordHardObservation() {
	for _, u := range e.units {
		if u.live {
			e.recordHardPosition(&e.teams[u.team], u.Position)
		}
	}
	for ti := 0; ti < e.our; ti++ {
		t := &e.teams[ti]
		if t.explored == nil {
			t.explored = make([]bool, len(e.board.floor))
		}
		for _, u := range e.roster(ti) {
			if !u.live {
				continue
			}
			for _, p := range e.vision(u.Mouse) {
				i := e.board.index(p)
				if !t.explored[i] {
					t.explored[i] = true
					t.Explored++
				}
				if t.FirstExitTurn == 0 && p == e.board.center && e.board.open(p) {
					t.FirstExitTurn = e.turn
				}
			}
		}
	}
}

func (e *Engine) log(i int, format string, args ...any) {
	u := &e.units[i]
	e.logTeam(&e.teams[u.team], "mouse "+u.ID+" "+format, args...)
}
func (e *Engine) logTeam(t *team, format string, args ...any) {
	msg := api.LogMessage{Time: virtualTime(e.turn + 1).Format(time.RFC3339Nano), Message: fmt.Sprintf(format, args...)}
	if len(t.logs) == 50 {
		copy(t.logs, t.logs[1:])
		t.logs = t.logs[:49]
	}
	t.logs = append(t.logs, msg)
}
func (e *Engine) remove(i int, cause string) {
	u := &e.units[i]
	t := &e.teams[u.team]
	if owner, occupied := e.occ[u.Position]; !e.board.hard || occupied && owner == i {
		delete(e.occ, u.Position)
	}
	u.live = false
	inv := game.Inventory{Pocket: u.Pocket, Equipment: u.Equipment}
	u.Pocket, u.Equipment = game.Pocket{}, game.Equipment{}
	if cause == "evacuated" {
		t.Evacuated++
		t.DeliveredCoins += inv.Coins
		t.Score += 1 + 15*inv.Coins
		e.log(i, "evacuated at %v", u.Position)
		return
	}
	t.tripLoss++
	switch cause {
	case "recall":
		t.Losses.Recall++
		e.log(i, "recalled")
		return
	case "spawn":
		t.Losses.Spawn++
	case "hatch":
		t.Losses.Hatch++
	case "ball":
		t.Losses.Ball++
	case "enemy":
		t.Losses.Enemy++
		if e.board.hard {
			if inv.Coins < 2 {
				t.EnemyLossesLow++
			} else {
				t.EnemyLossesHigh++
			}
		}
	}
	if inv != (game.Inventory{}) {
		e.board.bags[u.Position] = append(e.board.bags[u.Position], bag{Inventory: inv, owner: u.team})
	}
	if t.Finals != nil {
		t.Finals.recordDeath(e.board, u.Position, cause, inv.Coins)
	}
	if e.board.hard && cause == "spawn" {
		e.log(i, "died from overstaying in the spawn")
	} else {
		e.log(i, "died at %v", u.Position)
	}
}
func (e *Engine) damage(i, amount int, cause string) {
	u := &e.units[i]
	u.HP = max(0, u.HP-amount)
	if u.HP == 0 {
		e.remove(i, cause)
	}
}

func (e *Engine) activeTrap(p point) (game.Trap, bool) {
	t, ok := e.board.traps[p]
	return t, ok && e.turn >= t.ActiveAgainTurn
}
func (e *Engine) teleport(i int) {
	u := &e.units[i]
	from := u.Position
	var choices [317]point // number of lattice points in a closed radius-10 disc
	n := 0
	for y := -10; y <= 10; y++ {
		for x := -10; x <= 10; x++ {
			p := from.Add(point{x, y})
			if x*x+y*y > 100 || !e.board.open(p) || e.board.spawn(p) != 0 {
				continue
			}
			if _, used := e.occ[p]; !used {
				choices[n] = p
				n++
			}
		}
	}
	if n > 0 {
		delete(e.occ, from)
		u.Position = choices[e.teams[u.team].teleportRNG.IntN(n)]
		e.occ[u.Position] = i
	}
	e.log(i, "teleported %v -> %v", from, u.Position)
}
func (e *Engine) fire(i int, plan *intent) {
	u := &e.units[i]
	p := u.Position
	t, ok := e.activeTrap(p)
	if !ok {
		return
	}
	t.ActiveAgainTurn = e.turn + 6
	if e.board.finals {
		// 18532: hatch at [240,439] N=466 and teleport at [163,659]
		// N=25 both allowed N+4 passage and triggered again at N+5.
		t.ActiveAgainTurn = e.turn + 5
	}
	e.board.traps[p] = t
	if hits := e.teams[u.team].Triggers; hits != nil {
		if t.Type == "teleport" {
			hits.Teleport++
		} else {
			hits.Hatch++
		}
	}
	plan.stopped = true
	if !e.rules.OmitStaticTrapEvents {
		team := &e.teams[u.team]
		team.events = append(team.events, game.TrapEvent{MouseID: u.ID, Position: p, Type: t.Type})
	}
	if t.Type == "teleport" {
		plan.reason = "teleport"
		e.teleport(i)
		if u.Position != p {
			plan.trace = append(plan.trace, u.Position)
		}
		return
	}
	plan.reason = "trap"
	damage := 50
	if u.Equipment.Cap > 0 {
		u.Equipment.Cap = 0
		damage = 0
	}
	e.log(i, "fell into a hatch at %v and took damage %d (HP %d/100)", p, damage, max(0, u.HP-damage))
	e.damage(i, damage, "hatch")
}

func direction(d point) game.Dir {
	for _, v := range game.Directions {
		if d == v.Delta() {
			return v
		}
	}
	return ""
}
func (e *Engine) prepare(i int, a game.MouseAction, p *intent) {
	u := &e.units[i]
	p.a = a
	p.action = "wait"
	reject := func(why string) {
		p.reason = why
		p.action = "wait"
		e.teams[u.team].Invalid++
		e.log(i, "action rejected: %s", why)
	}
	if a.Target == "" && a.Boost {
		reject("invalid")
		return
	}
	switch {
	case len(a.Path) > 0 || a.Target != "":
		limit := u.Speed
		if a.Heal != 0 {
			reject("invalid")
			return
		}
		p.action = "move"
		if a.Target != "" {
			p.action = "dash"
			limit = e.baseDash() + 1 + 2*u.Equipment.Boots // Includes the target cell.
			if a.Boost {
				if u.Pocket.Cheese < 1 {
					reject("noCheese")
					return
				}
				limit += 3
			}
			j, known := e.ids[a.Target]
			if !known || !e.units[j].live || e.units[j].team == u.team || u.DashCooldown != 0 || len(a.Path) == 0 {
				reject("invalid")
				return
			}
			to := e.units[j].Position
			prev := u.Position
			if len(a.Path) > 1 {
				prev = a.Path[len(a.Path)-2]
			}
			seen := false
			if u.team < e.our || e.board.finals {
				v := e.vision(u.Mouse)
				_, seen = slices.BinarySearchFunc(v, to, comparePoint)
			} else {
				seen = e.localSight(u.Mouse, to)
			}
			if a.Path[len(a.Path)-1] != to || prev.Add(u.Facing.Delta()) != to || !seen {
				reject("invalid")
				return
			}
			p.target = j
		}
		if len(a.Path) > limit {
			reject("invalid")
			return
		}
		prev := u.Position
		for _, q := range a.Path {
			if prev.Dist(q) != 1 {
				reject("invalid")
				return
			}
			prev = q
		}
	case a.Heal != 0:
		if a.Heal < 0 || a.Heal > u.Pocket.Cheese || a.Facing != "" {
			reject("invalid")
			return
		}
		p.action = "heal"
	case a.Facing != "":
		if direction(a.Facing.Delta()) == "" {
			reject("invalid")
			return
		}
		p.action = "turn"
	}
}

// Step resolves commands against the state visible at the beginning of the turn.
// Unit slots stay in stable team/slot order across every simultaneous phase.
func (e *Engine) Step(commands []game.Command) {
	if e.turn > e.last {
		return
	}
	if e.board.hard {
		e.recordHardObservation()
	}
	plans := make([]intent, len(e.units))
	counts := make([]int, len(e.teams))
	recall := make([]bool, len(e.teams))
	for i := range e.teams {
		e.teams[i].moves = nil
		e.teams[i].events = nil
	}
	for i, u := range e.units {
		if u.live {
			counts[u.team]++
			plans[i] = intent{active: true, start: u.Position, facing: u.Facing, action: "wait", target: -1, trace: []point{u.Position}}
		}
	}
	for ti, cmd := range commands {
		if ti >= len(e.teams) {
			break
		}
		if cmd.RoundID != e.roundID || cmd.TurnNo != e.turn {
			if cmd.Recall || len(cmd.Mice) > 0 {
				e.teams[ti].Invalid++
			}
			continue
		}
		recall[ti] = cmd.Recall && counts[ti] > 0 && counts[ti] <= 2
		if cmd.Recall && !recall[ti] {
			e.teams[ti].Invalid++
		}
		if recall[ti] {
			continue
		}
		for _, a := range cmd.Mice {
			i, ok := e.ids[a.ID]
			if !ok || !e.units[i].live || e.units[i].team != ti || plans[i].a.ID != "" {
				e.teams[ti].Invalid++
				continue
			}
			e.prepare(i, a, &plans[i])
		}
	}
	// 1. Stationary traps, including reactivation under a mouse.
	for i := range plans {
		if e.units[i].live {
			e.fire(i, &plans[i])
		}
	}
	// 2. Spawn damage starts on the eleventh turn in the room.
	for i := range e.units {
		u := &e.units[i]
		if u.live && e.board.spawn(u.Position) != 0 && e.turn-e.teams[u.team].start >= 10 {
			if e.board.hard {
				e.log(i, "took 10 spawn damage for overstaying (HP %d)", max(0, u.HP-10))
			} else {
				e.log(i, "took spawn damage 10 (HP %d/100)", max(0, u.HP-10))
			}
			e.damage(i, 10, "spawn")
		}
	}
	// 3. Turning and healing change the state used for simultaneous attacks.
	for i, p := range plans {
		u := &e.units[i]
		if !u.live {
			continue
		}
		switch p.action {
		case "turn":
			u.Facing = p.a.Facing
		case "heal":
			if u.HP < 100 {
				u.Pocket.Cheese -= p.a.Heal
				u.HP = min(100, u.HP+50*p.a.Heal)
			}
		}
	}
	// 4–5. Complete all dashes before computing any hit or removing a victim.
	e.movement(plans, true)
	e.strike(plans)
	// 6. Eligibility for recall was frozen before phase 1.
	for i := range e.units {
		u := &e.units[i]
		if u.live && recall[u.team] {
			plans[i].action, plans[i].reason = "recall", "recalled"
			e.remove(i, "recall")
		}
	}
	// 7. Ordinary movement and swept ball trajectories.
	e.movement(plans, false)
	if e.board.hard {
		e.rollHard(plans)
	} else {
		e.roll(plans)
	}
	// 8. Endpoint loot and scoring precede expedition penalties and new squads.
	e.finish(plans)
	e.turn++
}
