package sim

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/world"
)

type Rules struct {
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
}

func (s Stats) lost() int { l := s.Losses; return l.Hatch + l.Ball + l.Enemy + l.Spawn + l.Recall }

type team struct {
	Stats
	respawnRNG, teleportRNG  *rand.Rand
	start, tripLoss, respawn int
	moves                    []game.MoveResult
	events                   []game.TrapEvent
	logs                     []api.LogMessage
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
	path, trace                        []point
}
type Engine struct {
	board                    *arena
	rules                    Rules
	turn, last, our          int
	roundID                  string
	teams                    []team
	units                    []unit
	occ                      map[point]int
	ids                      map[string]int
	views                    map[viewKey][]point
	initialSpawns, resources *rand.Rand
	pending                  [3]int
	ballForecast             ballForecast
}

// NewEngine starts one seeded round. Team indices match the CLI order: our
// bots first and then the three repeating rival archetypes. Step accepts one
// command per team in the same order, with IDs and turn from Snapshot.
func NewEngine(o Options, ourTeams int, overlay *Overlay) (*Engine, error) {
	if err := o.validate(ourTeams); err != nil {
		return nil, err
	}
	a, err := generateProfile(o.Diameter, o.Teams, o.Seed, o.Densities, overlay, o.Profile)
	if err != nil {
		return nil, err
	}
	return newEngine(a, o.Seed, o.Turns, teamNames(o.Teams, ourTeams), ourTeams, o.Rules), nil
}

func newEngine(a *arena, seed int64, turns int, names []string, our int, rules Rules) *Engine {
	e := &Engine{board: a, turn: 1, last: turns, roundID: fmt.Sprintf("sim-%d", seed), our: our, rules: rules,
		teams: make([]team, len(names)), units: make([]unit, squad*len(names)), occ: make(map[point]int), ids: make(map[string]int), views: make(map[viewKey][]point),
		initialSpawns: stream(seed, 5), resources: stream(seed, 7)}
	for i, name := range names {
		e.teams[i].Name = name
		e.teams[i].respawnRNG = stream(seed, 10000+2*uint64(i))
		e.teams[i].teleportRNG = stream(seed, 10001+2*uint64(i))
		e.spawnTeam(i, 1)
	}
	return e
}
func (e *Engine) spawnTeam(ti, turn int) {
	var free []int
	for j, r := range e.board.rooms {
		empty := true
		for _, p := range r.cells {
			if _, used := e.occ[p]; used {
				empty = false
				break
			}
		}
		if empty {
			free = append(free, j)
		}
	}
	if len(free) == 0 {
		return
	}
	rng := e.teams[ti].respawnRNG
	if turn == 1 {
		rng = e.initialSpawns
	}
	r := e.board.rooms[free[rng.IntN(len(free))]]
	rng.Shuffle(len(r.cells), func(i, j int) { r.cells[i], r.cells[j] = r.cells[j], r.cells[i] })
	t := &e.teams[ti]
	t.start, t.respawn, t.tripLoss = turn, 0, 0
	for j := range squad {
		i := ti*squad + j
		id := fmt.Sprintf("%s-%04d-%d", t.Name, t.Trips+1, j)
		delete(e.ids, e.units[i].ID)
		e.units[i] = unit{Mouse: game.Mouse{ID: id, Position: r.cells[j], Facing: game.Up, HP: 100, Speed: 5}, team: ti, live: true}
		e.ids[id] = i
		e.occ[r.cells[j]] = i
	}
}

func (e *Engine) log(i int, format string, args ...any) {
	u := &e.units[i]
	t := &e.teams[u.team]
	msg := api.LogMessage{Time: virtualTime(e.turn + 1).Format(time.RFC3339Nano), Message: "mouse " + u.ID + " " + fmt.Sprintf(format, args...)}
	if len(t.logs) == 50 {
		copy(t.logs, t.logs[1:])
		t.logs = t.logs[:49]
	}
	t.logs = append(t.logs, msg)
}
func (e *Engine) remove(i int, cause string) {
	u := &e.units[i]
	t := &e.teams[u.team]
	delete(e.occ, u.Position)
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
	}
	if inv != (game.Inventory{}) {
		e.board.bags[u.Position] = append(e.board.bags[u.Position], bag{Inventory: inv, owner: u.team})
	}
	e.log(i, "died at %v", u.Position)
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
	e.board.traps[p] = t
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
			limit = 9 + 2*u.Equipment.Boots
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
			if u.team < e.our {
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
			e.log(i, "took spawn damage 10 (HP %d/100)", max(0, u.HP-10))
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
	e.roll(plans)
	// 8. Endpoint loot and scoring precede expedition penalties and new squads.
	e.finish(plans)
	e.turn++
}
