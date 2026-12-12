package sim

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func hardField(teams int) *Engine {
	a := newArena(61)
	a.hard, a.live = true, true
	for i := range a.floor {
		a.floor[i] = a.inside(a.pos(i))
	}
	rules := DefaultRules()
	rules.BallDisarmTurns = 0
	return newEngine(a, 42, 900, teamNames(teams, teams), teams, rules)
}

func hasHardLog(e *Engine, fragment string) bool {
	return slices.ContainsFunc(e.teams[0].logs, func(m api.LogMessage) bool { return strings.Contains(m.Message, fragment) })
}

func TestHardStableUUIDsAndSpawnLogs(t *testing.T) {
	e := hardField(2)
	cells := []point{{10, 11}, {10, 12}, {10, 13}, {10, 14}, {10, 15}}
	e.board.rooms = []room{{hardCells: cells}}
	for _, p := range cells {
		e.board.group[e.board.index(p)] = 1
	}
	e.spawnTeam(0, 1)
	ids := map[string]bool{}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for i := range squad {
		u := &e.units[i]
		if !u.live || !uuid.MatchString(u.ID) || ids[u.ID] {
			t.Fatalf("slot %d: bad deterministic ID %q", i, u.ID)
		}
		ids[u.ID] = true
		u.HP = 10
	}
	e.turn = 11
	step(e)
	for id := range ids {
		for _, msg := range []string{"took 10 spawn damage for overstaying (HP 0)", "died from overstaying in the spawn"} {
			if !hasHardLog(e, fmt.Sprintf("mouse %s %s", id, msg)) {
				t.Errorf("log missing for %s: %s", id, msg)
			}
		}
	}
	for e.turn <= 16 {
		step(e)
	}
	if !hasHardLog(e, "no mice left in the maze — respawned 5 in respawn room 1") {
		t.Fatalf("no respawn message: %v", e.teams[0].logs)
	}
	for i := range squad {
		if u := e.units[i]; !u.live || !ids[u.ID] || u.ID != mouseUUID(e.roundID, i) {
			t.Fatalf("slot %d did not reuse UUID: %+v", i, u)
		}
	}
	enemy := mouse(e, 5, point{8, 11}, game.Right)
	step(e, move(enemy, point{9, 11}, point{10, 11}, point{11, 11}))
	log := fmt.Sprintf("mouse %s move truncated at [10 11]: cannot enter respawn room 1 from the maze (1/3 steps)", enemy.ID)
	if !slices.ContainsFunc(e.teams[1].logs, func(m api.LogMessage) bool { return m.Message == log }) {
		t.Fatalf("want %q; got %+v", log, e.teams[1].logs)
	}
}

func TestHardFOVNoOffRayExposure(t *testing.T) {
	e := hardField(3)
	o := mouse(e, 0, point{30, 30}, game.Right)
	target := point{33, 31}
	e.board.floor[e.board.index(point{32, 31})] = false
	mouse(e, 5, target, game.Left)
	before := e.vision(o.Mouse)
	if slices.Contains(before, target) {
		t.Fatal("wall should occlude target")
	}
	mouse(e, 10, point{30, 29}, game.Down)
	if after := e.vision(o.Mouse); slices.Contains(after, target) {
		t.Fatal("off-ray bystander exposed a target behind a wall")
	} else if slices.ContainsFunc(after, func(p point) bool { return !slices.Contains(before, p) }) {
		t.Fatal("occupants may hide, but must not expose, statically visible cells")
	}
	blocker := mouse(e, 11, point{31, 30}, game.Down)
	after := e.vision(o.Mouse)
	if !slices.Contains(after, blocker.Position) || slices.Contains(after, point{33, 30}) {
		t.Fatalf("a mouse on the ray should be visible and block cells behind it")
	}
	for _, v := range e.Snapshot(0).Enemy {
		if v.Position == target {
			t.Fatal("occluded target leaked into snapshot/seenBy")
		}
	}
}

func TestHardFOVHiddenMouseDoesNotBecomeOccluder(t *testing.T) {
	e := hardField(3)
	observer := mouse(e, 0, point{30, 30}, game.Right)
	e.board.floor[e.board.index(point{30, 28})] = false
	hidden := mouse(e, 5, point{31, 25}, game.Left)
	target := point{32, 23}
	before := e.vision(observer.Mouse)
	if slices.Contains(before, hidden.Position) || !slices.Contains(before, target) {
		t.Fatal("fixture must hide the mouse but not the target cell")
	}
	mouse(e, 10, point{31, 30}, game.Left)
	if !slices.Contains(e.vision(observer.Mouse), target) {
		t.Fatal("visible off-ray mouse activated a hidden occluder")
	}
}

func TestHardFOVForwardHalfPlane(t *testing.T) {
	e := hardField(1)
	observer := game.Mouse{Position: point{30, 30}, Facing: game.Left}
	// Relative offsets from 18529 T2 seenBy: forward 8, side 18;
	// a second witness from that turn is directly beside its observer.
	wide, sideways, behind := point{22, 12}, point{30, 25}, point{31, 25}
	view := e.vision(observer)
	if !slices.Contains(view, wide) || !slices.Contains(view, sideways) || slices.Contains(view, behind) {
		t.Fatal("expected the observed 90-degree half-angle, not a 90-degree total cone")
	}
	if !e.localSight(observer, sideways) || e.localSight(observer, behind) {
		t.Fatal("rivals must use the same angular bound")
	}
}

func TestHardBallBounceCanHitTwice(t *testing.T) {
	e := hardField(1)
	u := mouse(e, 0, point{16, 10}, game.Right)
	u.Equipment.Cap = 1
	e.board.balls = []ball{{pos: point{15, 10}, facing: game.Right}}
	e.board.floor[e.board.index(point{18, 10})] = false
	step(e)
	if !u.live || u.HP != 25 || u.Equipment.Cap != 0 ||
		!hasHardLog(e, "hit by rolling ball, damage 0") ||
		!hasHardLog(e, "hit by rolling ball, damage 75") {
		t.Fatalf("bounce must hit once per leg and spend cap only once: %+v %v", u, e.teams[0].logs)
	}
	if b := e.board.balls[0]; b.pos != (point{13, 10}) || b.again != e.turn {
		t.Fatalf("six steps, no disarm turns: %+v turn=%d", b, e.turn)
	}
}

func TestHardBallHitBeforeLethalHatch(t *testing.T) {
	e := hardField(1)
	u := mouse(e, 0, point{10, 10}, game.Down)
	u.Speed = 7
	e.board.balls = []ball{{pos: point{8, 12}, facing: game.Right}}
	e.board.traps[point{10, 15}] = game.Trap{Type: "hatch"}
	step(e, move(u, point{10, 11}, point{10, 12}, point{10, 13}, point{10, 14}, point{10, 15}, point{10, 16}, point{10, 17}))
	m := e.teams[0].moves[0]
	if u.live || m.Steps != 5 || m.Requested != 7 || m.Reason != "trap" || e.teams[0].Losses.Hatch != 1 {
		t.Fatalf("18531 T643 witness: %+v %+v", u, m)
	}
	logs := e.teams[0].logs
	if len(logs) < 2 || !strings.Contains(logs[0].Message, "rolling ball, damage 75 (HP 25/100)") ||
		!strings.Contains(logs[1].Message, "fell into a hatch") {
		t.Fatalf("expected ordered ball then hatch: %+v", logs)
	}
}

func TestHardBallDeathTruncatesOrdinaryPath(t *testing.T) {
	e := hardField(1)
	u := mouse(e, 0, point{10, 10}, game.Down)
	u.HP, u.Pocket.Coins = 75, 1
	e.board.balls = []ball{{pos: point{8, 12}, facing: game.Right}}
	p := point{10, 12}
	step(e, move(u, point{10, 11}, p, point{10, 13}))
	m := e.teams[0].moves[0]
	if u.live || u.Position != p || m.Steps != 2 || e.teams[0].Steps != 2 || e.teams[0].Losses.Ball != 1 ||
		len(e.board.bags[p]) != 1 || e.board.bags[p][0].Coins != 1 {
		t.Fatalf("ball casualty/drop at impact: %+v %+v %+v", u, m, e.board.bags)
	}
	step(e)
	if d := e.teams[0].MinDist; d != math.Sqrt(800) {
		t.Fatalf("closest live observation must be at [10,10], not the fatal hit tile: %g", d)
	}
}

func TestHardRimHunterAndMetrics(t *testing.T) {
	e := hardField(3)
	u := mouse(e, 5, point{30, 20}, game.Right)
	v := mouse(e, 0, point{33, 20}, game.Right)
	w := mouse(e, 10, point{34, 20}, game.Right)
	w.Pocket.Coins, v.HP, v.ImmunityTurns = 2, 25, 1
	r := rival{kind: rimHunter, rng: stream(42, 7)}
	cmd := r.decide(e, 1, e.forecast())
	if len(cmd.Mice) != 1 || cmd.Mice[0].Target != v.ID {
		t.Fatalf("hunter should try to dash at low-cargo immune wounded scout: %+v", cmd.Mice)
	}
	step(e, cmd.Mice[0])
	if !v.live || v.HP != 25 || u.DashCooldown == 0 {
		t.Fatal("rim hunter attempts dash but immunity still protects the victim")
	}
	u.DashCooldown = 0
	step(e, attack(u, v))
	if v.live || e.teams[0].EnemyLossesLow != 1 || e.teams[0].EnemyLossesHigh != 0 {
		t.Fatalf("low cargo kill should be counted separately: %+v", e.teams[0].Stats)
	}
	e.remove(10, "enemy")
	if e.teams[2].EnemyLossesHigh != 1 || e.teams[2].EnemyLossesLow != 0 {
		t.Fatalf("high cargo kill should be counted separately: %+v", e.teams[2].Stats)
	}
	f := hardField(1)
	observer := mouse(f, 0, point{30, 20}, game.Down)
	view := f.Snapshot(0)
	step(f)
	m := f.teams[0].Stats
	if m.FirstExitTurn != 1 || m.MinDist != 10 || m.Explored != len(view.Cells)+len(view.Walls) {
		t.Fatalf("invalid real observed-map metrics for %v, snapshot cells %d: %+v", observer.Position, len(view.Cells)+len(view.Walls), m)
	}
}
