package strategy

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

type p = game.Point

func TestSampleAllFiveLeaveSpawnInOneTurn(t *testing.T) {
	b, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	var a game.Snapshot
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	var tr world.Tracker
	cfg := game.DefaultConfig()
	a.TurnNo, a.Size = 1, &[2]int{911, 911}
	tr.Update(a, time.Unix(100, 0), time.Time{}, cfg)
	w := &tr.World
	baseline := len(w.Grid)
	d := new(Planner).Decide(context.Background(), w, cfg)
	repeated := new(Planner).Decide(context.Background(), w, cfg)
	if !reflect.DeepEqual(d, repeated) || baseline != len(w.Grid) {
		t.Fatal("stateful planner")
	}
	d, notes := rules.ValidateAndSanitize(w, d)
	if len(notes) != 0 || len(d.Mice) != 5 {
		t.Fatal(d, notes)
	}
	seen := map[p]bool{}
	for _, a := range d.Mice {
		if len(a.Path) == 0 || len(a.Path) > 5 {
			t.Fatal(a)
		}
		for _, q := range a.Path {
			if w.Grid[q].Kind == game.Unknown {
				t.Fatal("blind step in known corridor", a)
			}
		}
		end := a.Path[len(a.Path)-1]
		if end[1] >= 891 || w.Grid[end].Kind != game.Floor || seen[end] {
			t.Fatal("bad endpoint", end)
		}
		seen[end] = true
	}
}
func ground(width, height int, mice ...game.Mouse) *game.World {
	w := &game.World{Snapshot: game.Snapshot{RoundID: "r", TurnNo: 3, Mice: mice}, Grid: make(game.Grid), Loot: make(map[p]game.Loot), TrapsKnown: make(map[p]game.Trap), BallDangerHard: make(map[p]int), DashDanger: make(map[p]bool), Visits: make(map[p]int), ObservedAt: time.Unix(100, 0), TurnDuration: time.Second}
	w.Estimate = game.Estimate{Valid: true, Center: p{max(0, width-1), height / 2}, Radius: float64(max(30, width, height))}
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			w.Grid[p{x, y}] = game.Cell{Kind: game.Floor}
		}
	}
	for _, mouse := range mice {
		w.Visits[mouse.Position] = w.TurnNo
	}
	return w
}
func m(id string, x, y, coins int) game.Mouse {
	return game.Mouse{ID: id, Position: p{x, y}, Speed: 5, HP: 100, Pocket: game.Pocket{Coins: coins}}
}
func plan(t *testing.T, w *game.World, cfg game.Config) game.TickDecision {
	t.Helper()
	d := new(Planner).Decide(context.Background(), w, cfg)
	_, warn := rules.ValidateAndSanitize(w, d)
	if len(warn) > 0 {
		t.Fatalf("planner produced invalid action: %v", warn)
	}
	return d
}
func TestLootStopsOnCellAndDispatcher(t *testing.T) {
	w := ground(8, 3, m("far", 0, 1, 0), m("near", 4, 1, 0))
	goal := p{5, 1}
	w.Loot[goal] = game.Loot{Pocket: game.Pocket{Coins: 4}, LastSeenTurn: w.TurnNo}
	d := plan(t, w, game.DefaultConfig())
	if d.Goals["near"].Target != goal || d.Goals["near"].Mode != "loot" || d.Goals["far"].Target == goal {
		t.Fatal("claim allocation", d.Goals)
	}
	for _, a := range d.Mice {
		if a.ID == "near" && !slices.Equal(a.Path, []p{goal}) {
			t.Fatal("overshot loot", a)
		}
	}
	w.Loot[goal] = game.Loot{Equipment: game.Equipment{Boots: 1}, LastSeenTurn: w.TurnNo}
	if d = plan(t, w, game.DefaultConfig()); d.Goals["near"].Mode != "loot" {
		t.Fatal("ignored boots", d.Goals)
	}
	w.TurnNo = 100
	if d = plan(t, w, game.DefaultConfig()); d.Goals["near"].Mode == "loot" {
		t.Fatal("chased stale item")
	}
}
func TestSafePathHealingAndCarryThreat(t *testing.T) {
	w := ground(7, 3, m("courier", 0, 1, 2))
	w.Loot[p{4, 1}] = game.Loot{Pocket: game.Pocket{Coins: 3}, LastSeenTurn: 3}
	w.BallDangerHard[p{1, 1}] = 1
	w.TrapsKnown[p{1, 0}] = game.Trap{Type: "hatch", ActiveAgainTurn: 3}
	d := plan(t, w, game.DefaultConfig())
	if d.Goals["courier"].Target != (p{4, 1}) {
		t.Fatal(d.Goals)
	}
	for _, q := range d.Mice[0].Path {
		if w.Hazard(q, 0) {
			t.Fatal("unsafe crossing")
		}
	}
	w.DashDanger[p{4, 1}] = true
	d = plan(t, w, game.DefaultConfig())
	path := d.Mice[0].Path
	if len(path) > 0 && w.DashDanger[path[len(path)-1]] {
		t.Fatal("courier ended in dash zone")
	}
	w.Mice[0].HP = 50
	w.Mice[0].Pocket.Cheese = 1
	if d = plan(t, w, game.DefaultConfig()); d.Mice[0].Heal != 1 || len(d.Mice[0].Path) != 0 {
		t.Fatal("did not heal", d)
	}
}
func TestEnemyFacingDashRangeAndCooldown(t *testing.T) {
	s := game.Snapshot{RoundID: "r", TurnNo: 2, Enemy: []game.EnemyMouse{{Mouse: game.Mouse{Position: p{0, 0}, Facing: game.Right, Speed: 7, Equipment: game.Equipment{Boots: 1}, Pocket: game.Pocket{Cheese: 1}}}}}
	var tr world.Tracker
	tr.Update(s, time.Unix(1, 0), time.Time{}, game.DefaultConfig())
	if !tr.World.DashDanger[p{14, 0}] || tr.World.DashDanger[p{15, 0}] || tr.World.DashDanger[p{-1, 0}] {
		t.Fatal("dash range or field of view")
	}
	s.TurnNo++
	s.Enemy[0].DashCooldown = 2
	tr.Update(s, time.Unix(2, 0), time.Time{}, game.DefaultConfig())
	if len(tr.World.DashDanger) != 0 {
		t.Fatal("enemy on cooldown")
	}
}
func TestExitZoneAndDeadline(t *testing.T) {
	exit := p{3, 2}
	w := ground(7, 5, m("far", 0, 2, 5), m("near", 3, 1, 4), m("late", 6, 2, 1))
	w.Confirmed = []p{exit}
	w.Grid[exit] = game.Cell{Kind: game.ExitConfirmed}
	w.RoundEndAt = w.ObservedAt.Add(2 * time.Second)
	d := plan(t, w, game.DefaultConfig())
	ends := make(map[p]bool)
	for _, a := range d.Mice {
		end := d.Goals[a.ID].Target
		if len(a.Path) == 0 || a.Path[len(a.Path)-1] != end || ends[end] {
			t.Fatal("couriers must finish on distinct target cells this turn", a, ends)
		}
		ends[end] = true
		if a.ID == "near" {
			if len(a.Path) != 1 || end != exit {
				t.Fatal("shortest arrival lost", a)
			}
		} else if end[0] < 1 || end[0] > 5 || end[1] < 0 || end[1] > 4 || d.Goals[a.ID].Mode != "check candidate" {
			t.Fatal("courier missed exit search area", a, end)
		}
	}
	if len(d.Mice) != 3 {
		t.Fatal(d)
	}
	w.RoundEndAt = time.Time{}
	w.Expedition.Evacuated = 1
	loot := p{6, 3}
	w.Loot[loot] = game.Loot{Pocket: game.Pocket{Coins: 2}, LastSeenTurn: w.TurnNo}
	if d = plan(t, w, game.DefaultConfig()); d.Goals["late"] != (game.Goal{Mode: "loot", Target: loot}) {
		t.Fatal("light courier skipped eligible loot before deadline", d.Goals)
	}
	delete(w.Loot, loot)
	w.Mice = []game.Mouse{m("belt", 0, 2, 4)}
	w.Mice[0].Equipment.Belt = 1
	w.Expedition.Evacuated = 0
	if d = plan(t, w, game.DefaultConfig()); d.Goals["belt"].Mode == "exit" {
		t.Fatal("ignored belt threshold")
	}
	w.Mice[0].Pocket.Coins = 6
	if d = plan(t, w, game.DefaultConfig()); d.Goals["belt"].Mode != "exit" {
		t.Fatal("belt carrier did not return")
	}
}

func TestSimultaneousConfirmedEvacuations(t *testing.T) {
	cfg := game.DefaultConfig()
	var tr world.Tracker
	left, right := p{3, 0}, p{5, 0}
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{m("a", 1, 0, 1), m("b", 6, 0, 1)}}
	for x := 0; x < 7; x++ {
		s.Cells = append(s.Cells, p{x, 0})
	}
	update := func() { tr.Update(s, time.Unix(int64(s.TurnNo), 0), time.Time{}, cfg) }
	update()
	s.TurnNo++
	s.Mice = nil
	s.Moves = []game.MoveResult{{MouseID: "a", Position: &left}, {MouseID: "b", Position: &right}}
	update()
	tr.ApplyLogs([]api.LogMessage{{Message: "a evacuated at [3 0]"}, {Message: "b evacuated at [5 0]"}})
	s.TurnNo += 5
	s.Moves = nil
	s.Mice = []game.Mouse{m("flexible", 4, 0, 5), m("only-left", 1, 0, 4)}
	for i := range s.Mice {
		s.Mice[i].Speed = 2
	}
	update()
	d := plan(t, &tr.World, cfg)
	if len(d.Mice) != 2 || d.Goals["flexible"] != (game.Goal{Mode: "exit", Target: right}) ||
		d.Goals["only-left"] != (game.Goal{Mode: "exit", Target: left}) {
		t.Fatal(d)
	}
	tr.Remember(d.Command)
	for _, a := range d.Mice {
		end := d.Goals[a.ID].Target
		if len(a.Path) == 0 || a.Path[len(a.Path)-1] != end {
			t.Fatal(a)
		}
		s.Moves = append(s.Moves, game.MoveResult{MouseID: a.ID, Completed: true, Position: &end})
	}
	s.TurnNo++
	s.Mice = nil
	update()
	if e := tr.World.Expedition; e.Evacuated != 2 || e.DeliveredCoins != 9 || e.PendingDisappearances != 0 || e.Score != 32+137 {
		t.Fatal(e)
	}
}

func TestExitParkingOnlyAfterAllSafeProbesExhausted(t *testing.T) {
	exit := p{3, 2}
	w := ground(7, 5, m("first", 3, 1, 4), m("second", 6, 2, 4))
	w.Confirmed = []p{exit}
	w.Grid[exit] = game.Cell{Kind: game.ExitConfirmed}
	for pos := range w.Grid {
		w.Visits[pos] = w.TurnNo
	}
	// The remaining unchecked diagonal is hazardous.
	last := p{5, 4}
	delete(w.Visits, last)
	w.BallDangerHard[last] = 1
	d := plan(t, w, game.DefaultConfig())
	if g := d.Goals["second"]; g.Mode != "queue" || g.Target.Dist(exit) != 1 {
		t.Fatal(d.Goals)
	}
	delete(w.BallDangerHard, last)
	d = plan(t, w, game.DefaultConfig())
	if g := d.Goals["second"]; g.Mode != "check candidate" || g.Target != last {
		t.Fatal(d.Goals)
	}
}

func TestRoundChangeDropsPreviousExitAndTrip(t *testing.T) {
	var tr world.Tracker
	cfg := game.DefaultConfig()
	exit, wall, trap := p{7, 3}, p{6, 4}, p{10, 5}
	s := game.Snapshot{RoundID: "old", TurnNo: 10, Mice: []game.Mouse{m("a", 1, 0, 4), m("waiting", 2, 0, 0)},
		Walls: []p{wall}, Coins: []game.LootStack{{3, 0, 1}}, TrapEvents: []game.TrapEvent{{Type: "hatch", Position: trap}}}
	tr.Update(s, time.Unix(10, 0), time.Time{}, cfg)
	s.TurnNo++
	s.Mice = s.Mice[1:]
	s.Moves = []game.MoveResult{{MouseID: "a", Position: &exit}}
	tr.Update(s, time.Unix(11, 0), time.Time{}, cfg)
	tr.ApplyLogs([]api.LogMessage{{Message: "a evacuated at [7 3]"}})
	w := &tr.World
	if w.Expedition.Score != 61 || w.Grid[wall].Kind != game.Wall || w.TrapsKnown[trap].Type != "hatch" {
		t.Fatal("fixture", w.Expedition, tr.Spawns)
	}
	s = game.Snapshot{RoundID: "new", TurnNo: 1}
	tr.Update(s, time.Unix(12, 0), time.Time{}, cfg)
	if len(w.Confirmed) != 0 || w.Estimate.Method != "prior center" ||
		w.Grid[exit].Kind != game.Unknown || len(w.Grid) != 0 || len(w.TrapsKnown)+len(w.Loot)+len(w.Visits)+len(tr.Spawns) != 0 || w.Expedition != (game.Expedition{}) {
		t.Fatal(w.Estimate, w.Grid, w.Expedition)
	}
	s.TurnNo++
	s.Mice = []game.Mouse{m("new", 20, 20, 0)}
	s.Cells = []p{{20, 20}, {21, 20}, {22, 20}, wall}
	tr.Update(s, time.Unix(13, 0), time.Time{}, cfg)
	if len(w.Confirmed) != 0 || w.Estimate.Method != "prior center" || w.Grid[wall].Kind != game.Floor {
		t.Fatal(w.Estimate, w.Grid[wall])
	}
}

func TestMultipleConfirmationsBoundExitProbes(t *testing.T) {
	w := ground(12, 12)
	w.Confirmed = []p{{3, 3}, {7, 7}}
	for _, c := range w.Confirmed {
		w.Grid[c] = game.Cell{Kind: game.ExitConfirmed}
	}
	w.Grid[p{3, 4}] = game.Cell{Kind: game.Wall}
	w.Grid[p{6, 7}] = game.Cell{Kind: game.Spawn}
	w.Visits[p{5, 5}] = w.TurnNo
	probes := w.ExitProbes()
	if !slices.Contains(probes, p{4, 4}) || !slices.Contains(probes, p{6, 6}) {
		t.Fatal(probes)
	}
	for _, q := range probes {
		if q[0] < 3 || q[0] > 7 || q[1] < 3 || q[1] > 7 || w.Grid[q].Kind != game.Floor || q == (p{5, 5}) ||
			(q[0] > 5 || q[1] > 5) && (q[0] < 5 || q[1] < 5) {
			t.Fatal("ineligible exit probe", q)
		}
	}
}

func TestUselessBagIsBlockedPerMouseAndInventory(t *testing.T) {
	var tr world.Tracker
	cfg := game.DefaultConfig()
	cfg.PriorCenter, cfg.InitialRadius = &p{5, 0}, 20
	bag := p{1, 0}
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{m("scout", 0, 0, 1)},
		Cells: []p{{0, 0}, bag, {2, 0}}, Bags: []game.LootBag{{Position: bag}}}
	update := func() { tr.Update(s, time.Unix(int64(s.TurnNo), 0), time.Time{}, cfg) }
	update()
	w := &tr.World
	d := plan(t, w, cfg)
	if d.Goals["scout"] != (game.Goal{Mode: "loot", Target: bag}) || !slices.Equal(d.Mice[0].Path, []p{bag}) {
		t.Fatal(d)
	}
	tr.Remember(d.Command)
	s.TurnNo++
	s.Mice[0].Position = bag
	update()
	next := plan(t, w, cfg)
	if path := next.Mice[0].Path; next.Goals["scout"].Mode == "loot" || len(path) == 0 || path[len(path)-1] == bag {
		t.Fatal("unchanged inventory after pickup", next)
	}
	dispatcher := &dispatch{w: w, cfg: cfg}
	value := func(m game.Mouse, p game.Point) float64 { return dispatcher.lootValue(m, p, 0) }
	mouse := s.Mice[0]
	other := mouse
	other.ID = "another"
	if value(mouse, bag) != 0 || value(other, bag) != cfg.Weights.Bag {
		t.Fatal("block must apply to this mouse only")
	}
	for i := 0; i < 6; i++ {
		changed := mouse
		fields := []*int{&changed.Pocket.Coins, &changed.Pocket.Cheese, &changed.Equipment.Boots, &changed.Equipment.Belt, &changed.Equipment.Armor, &changed.Equipment.Cap}
		*fields[i] = *fields[i] + 1
		if value(changed, bag) != cfg.Weights.Bag {
			t.Fatalf("inventory field %d did not unlock bag", i)
		}
	}
	s.TurnNo++
	s.Mice[0].Position = p{2, 0}
	s.Coins, s.Boots = []game.LootStack{{1, 0, 2}}, []p{bag}
	s.Bags[0].Cheese = 2
	update()
	if got := value(mouse, bag); got != 2*cfg.Weights.Coins+cfg.Weights.Boots {
		t.Fatal("loose loot on a blocked bag", got)
	}
	s.TurnNo++
	s.Cells, s.Bags, s.Coins, s.Boots = nil, nil, nil, nil
	update()
	if _, ok := w.BagBlocked[mouse.ID][bag]; !ok {
		t.Fatal("fog erased block")
	}
	s.TurnNo++
	s.Cells = []p{bag}
	update()
	if _, ok := w.BagBlocked[mouse.ID][bag]; ok {
		t.Fatal("depleted bag still blocked")
	}
	s.TurnNo++
	s.Bags = []game.LootBag{{Position: bag}}
	update()
	if value(mouse, bag) != cfg.Weights.Bag {
		t.Fatal("new bag at old position")
	}
}
func TestReturnSearchTestsUnvisitedCenterCells(t *testing.T) {
	w := ground(8, 3, m("m", 0, 1, 5))
	w.Estimate = game.Estimate{Valid: true, Center: p{4, 1}, Radius: 20}
	d := plan(t, w, game.DefaultConfig())
	a := d.Mice[0]
	if a.Path[len(a.Path)-1] != w.Estimate.Center {
		t.Fatal("crossed center without stopping", a)
	}
	w.Mice[0].Position = w.Estimate.Center
	w.Visits[w.Estimate.Center] = w.TurnNo
	d = plan(t, w, game.DefaultConfig())
	if g := d.Goals["m"]; g.Target == w.Estimate.Center || g.Target.Dist(w.Estimate.Center) != 1 {
		t.Fatal("did not scan next cell", g)
	}
}
func TestRecallInequalityAndGates(t *testing.T) {
	w := ground(31, 1, m("m", 0, 0, 1))
	w.Confirmed = []p{{30, 0}}
	w.Expedition = game.Expedition{Completed: 1, Rate: 5, Score: 100, AverageTurns: 12}
	w.RoundEndAt = w.ObservedAt.Add(40 * time.Second)
	cfg := game.DefaultConfig()
	if !plan(t, w, cfg).Recall {
		t.Fatal("profitable recall skipped")
	}
	for _, c := range []string{"cost", "deadline", "unknown exit", "unmeasured", "threshold", "disabled"} {
		t.Run(c, func(t *testing.T) {
			copy := *w
			conf := cfg
			switch c {
			case "cost":
				copy.Expedition.Rate = 1
			case "deadline":
				copy.RoundEndAt = w.ObservedAt.Add(16 * time.Second)
			case "unknown exit":
				copy.Confirmed = nil
			case "unmeasured":
				copy.Expedition.Completed = 0
			case "threshold":
				conf.RecallThreshold = 1
			case "disabled":
				conf.EnableRecall = false
			}
			if plan(t, &copy, conf).Recall {
				t.Fatal("recall should be held")
			}
		})
	}
}

func TestExpeditionFromSpawnToDeliveredCoins(t *testing.T) {
	cfg := game.DefaultConfig()
	cfg.PriorCenter, cfg.InitialRadius = nil, 7
	var tracker world.Tracker
	mouse := m("courier", 0, 0, 0)
	mouse.Speed = 2
	exit, stack := p{7, 0}, p{3, 0}
	arena := game.Snapshot{RoundID: "corridor", Size: &[2]int{15, 3}}
	for x := 0; x <= exit[0]; x++ {
		arena.Cells = append(arena.Cells, p{x, 0})
	}
	arena.Coins = []game.LootStack{{stack[0], stack[1], 4}}
	for turn := 1; turn < 12; turn++ {
		arena.TurnNo = turn
		arena.Mice = []game.Mouse{mouse}
		if mouse.Position == exit {
			arena.Mice = nil
		}
		logs := tracker.Update(arena, time.Unix(int64(turn), 0), time.Time{}, cfg)
		if len(arena.Mice) == 0 {
			if !logs {
				t.Fatal("missing evacuation check")
			}
			tracker.ApplyLogs([]api.LogMessage{{Message: "mouse courier evacuated at [7 0] with 4 coins"}})
			w := &tracker.World
			if w.Expedition.Score != 61 || w.Expedition.DeliveredCoins != 4 || !slices.Contains(w.Confirmed, exit) {
				t.Fatal(w.Expedition, w.Confirmed)
			}
			return
		}
		d := plan(t, &tracker.World, cfg)
		d, _ = rules.ValidateAndSanitize(&tracker.World, d)
		if len(d.Mice) != 1 || len(d.Mice[0].Path) == 0 || d.Mice[0].Target != "" {
			t.Fatal("courier stalled", turn, d)
		}
		tracker.Remember(d.Command)
		path := d.Mice[0].Path
		mouse.Position = path[len(path)-1]
		mouse.ImmunityTurns = max(0, 5-turn)
		if mouse.Position == stack && len(arena.Coins) > 0 {
			mouse.Pocket.Coins = 4
			arena.Coins = nil
		}
		position, alive := mouse.Position, true
		arena.Moves = []game.MoveResult{{MouseID: mouse.ID, Action: "move", Completed: true, Alive: &alive, Position: &position, Steps: len(path), Requested: len(path)}}
	}
	t.Fatal("courier did not reach the exit")
}

func TestFreespaceAdvancesThroughCorridorWithAlcoves(t *testing.T) {
	for _, speed := range []int{5, 7} {
		t.Run(strconv.Itoa(speed), func(t *testing.T) {
			center := p{450, 450}
			cfg := game.DefaultConfig()
			cfg.PriorCenter, cfg.InitialRadius = &center, 450
			mouse := m("scout", 330, 450, 1)
			mouse.Speed = speed
			arena := game.Snapshot{RoundID: "corridor"}
			var tracker world.Tracker
			visibleEnd, probes := 330+5*speed+2, 0
			for turn := 1; turn <= 12; turn++ {
				arena.TurnNo, arena.Mice = turn, []game.Mouse{mouse}
				arena.Cells, arena.Walls = nil, []p{{324, 450}}
				for x := 325; x <= visibleEnd; x++ {
					arena.Cells = append(arena.Cells, p{x, 450})
					arena.Walls = append(arena.Walls, p{x, 451})
					if x%8 == 0 {
						// The end of each alcove still borders fog.
						arena.Cells = append(arena.Cells, p{x, 449})
					} else {
						arena.Walls = append(arena.Walls, p{x, 449})
					}
				}
				w := &tracker.World
				tracker.Update(arena, time.Unix(int64(turn), 0), time.Time{}, cfg)
				d := plan(t, w, cfg)
				path := d.Mice[0].Path
				if d.Goals[mouse.ID].Mode != "search center" || len(path) != min(speed, visibleEnd-mouse.Position[0]+1) {
					t.Fatalf("turn %d at %v, visible through %d: %v", turn, mouse.Position, visibleEnd, d)
				}
				for i, step := range path {
					if step != (p{mouse.Position[0] + i + 1, 450}) {
						t.Fatalf("turn %d backtracked or took a side path: %v", turn, path)
					}
					if w.Grid[step].Kind == game.Unknown {
						if step[0] > visibleEnd {
							probes++
							visibleEnd = step[0] + 2*speed + 1
						}
					}
				}
				end := path[len(path)-1]
				if end.Dist(center) >= mouse.Position.Dist(center) {
					t.Fatal("lost radial progress", turn, path)
				}
				tracker.Remember(d.Command)
				mouse.Position = end
				arena.Moves = []game.MoveResult{{MouseID: mouse.ID, Position: &end, Requested: len(path), Steps: len(path), Completed: true}}
			}
			if probes < 2 || mouse.Position[0]-330 < 10*speed {
				t.Fatal("insufficient exploration", probes, mouse.Position)
			}
		})
	}
}

func TestFreespaceCorrectsWallFromDirectObservation(t *testing.T) {
	cfg := game.DefaultConfig()
	mouse := m("probe", 400, 455, 1)
	fog := p{401, 455}
	arena := game.Snapshot{RoundID: "r", TurnNo: 6, Mice: []game.Mouse{mouse}}
	var tracker world.Tracker
	planner := new(Planner)
	update := func() { tracker.Update(arena, time.Unix(int64(arena.TurnNo), 0), time.Time{}, cfg) }
	update()
	plan := func() []p {
		d := planner.Decide(context.Background(), &tracker.World, cfg)
		tracker.Remember(d.Command)
		return d.Mice[0].Path
	}
	if path := plan(); len(path) != 1 || path[0] != fog {
		t.Fatal("expected a single terminal fog probe", path)
	}
	arena.TurnNo++
	arena.Moves = []game.MoveResult{{MouseID: mouse.ID, Reason: "wall", Requested: 5, Steps: 0}}
	update()
	if path := plan(); tracker.World.Grid[fog].Kind != game.Wall || len(path) == 0 || path[0] == fog {
		t.Fatal("missed new obstacle", path)
	}
	arena.TurnNo++
	arena.Moves, arena.Cells = nil, []p{fog}
	update()
	if path := plan(); tracker.World.Grid[fog].Kind != game.Floor || path[0] != fog {
		t.Fatal("directly visible shortcut stayed blocked", path)
	}
}

func TestDistinctSafeEndpointsInFog(t *testing.T) {
	w := ground(3, 1, m("first", 1, 0, 1), m("second", 0, 0, 1))
	w.Estimate = game.Estimate{Valid: true, Center: p{45, 0}, Radius: 50}
	w.TrapsKnown[p{3, 0}] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo}
	d := plan(t, w, game.DefaultConfig())
	ends := map[p]bool{}
	for _, a := range d.Mice {
		if len(a.Path) == 0 {
			t.Fatal(a)
		}
		for _, q := range a.Path {
			if w.Hazard(q, 0) {
				t.Fatal("unsafe probe", a)
			}
		}
		end := a.Path[len(a.Path)-1]
		if ends[end] {
			t.Fatal("shared endpoint", d)
		}
		ends[end] = true
	}
}
