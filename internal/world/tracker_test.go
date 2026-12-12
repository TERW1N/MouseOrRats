package world

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

type point = game.Point

var at = time.Unix(1770000000, 0)

func frame(t *Tracker, s game.Snapshot) bool {
	return t.Update(s, at.Add(time.Duration(s.TurnNo)*time.Second), at.Add(time.Hour), game.DefaultConfig())
}
func nearOrigin(t *Tracker, s game.Snapshot) bool {
	cfg := game.DefaultConfig()
	cfg.PriorCenter = &point{}
	return t.Update(s, at.Add(time.Duration(s.TurnNo)*time.Second), at.Add(time.Hour), cfg)
}
func mouse(id string, p point, coins int) game.Mouse {
	return game.Mouse{ID: id, Position: p, HP: 100, Speed: 5, Pocket: game.Pocket{Coins: coins}}
}
func TestCircleFit(t *testing.T) {
	c := point{534, -99}
	points := []point{c.Add(point{50, 0}), c.Add(point{0, -50}), c.Add(point{-40, 30}), c.Add(point{-50, 0}), c.Add(point{30, 40})}
	for _, in := range [][]point{points[:3], points, append(points, point{300, 270})} {
		e, ok := FitCircle(in)
		if !ok || e.Center != c || math.Abs(e.Radius-50) > 1e-8 {
			t.Fatal(e, ok)
		}
	}
	if _, ok := FitCircle([]point{{0, 0}, {1, 1}, {2, 2}}); ok {
		t.Fatal("collinear fit")
	}
}

// Legacy captures omitted size. Provide direct room observations to exercise
// the circle estimator independently of the native-size spawn detector.
func observeRoom(tr *Tracker, cfg game.Config, cells ...point) {
	for _, p := range cells {
		tr.observeSpawn(p)
	}
	tr.updateEstimate(cfg, nil)
}

func TestSpawnCorridorAndSecondSpawnRefineCenter(t *testing.T) {
	b, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	var s game.Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	var tr Tracker
	cfg := game.DefaultConfig()
	cfg.PriorCenter, cfg.InitialRadius = nil, 390
	update := func(s game.Snapshot) { tr.Update(s, at.Add(time.Duration(s.TurnNo)*time.Second), time.Time{}, cfg) }
	update(s)
	observeRoom(&tr, cfg, point{529, 891}, point{528, 891}, point{530, 892}, point{530, 891}, point{529, 892}, point{528, 892})
	w := &tr.World
	if !w.Estimate.Valid || w.Estimate.Center != (point{529, 501}) || len(tr.Spawns) != 6 || w.Grid[point{529, 890}].Kind != game.Floor {
		t.Fatal(w.Estimate, tr.Spawns)
	}
	update(game.Snapshot{RoundID: s.RoundID, TurnNo: s.TurnNo + 1})
	next := game.Snapshot{RoundID: s.RoundID, TurnNo: s.TurnNo + 7, Mice: []game.Mouse{mouse("fresh", point{529, 191}, 0)}, Cells: []point{{529, 191}, {529, 192}, {529, 193}}}
	update(next)
	observeRoom(&tr, cfg, next.Mice[0].Position)
	if w.Estimate.Method != "two spawns" || w.Estimate.Center != (point{529, 541}) || w.Estimate.Radius != 350 {
		t.Fatal(w.Estimate)
	}
}
func TestOuterRingRecalculatesFromDistantObservations(t *testing.T) {
	cfg := game.DefaultConfig()
	cfg.PriorCenter, cfg.InitialRadius = nil, 52
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{mouse("m", point{0, 50}, 0)}, Cells: []point{{0, 50}, {0, 49}, {0, 48}}}
	tr.Update(s, at, time.Time{}, cfg)
	observeRoom(&tr, cfg, s.Mice[0].Position)
	s.TurnNo++
	s.Cells = []point{{50, 0}, {30, -40}, {-50, 0}, {-40, 30}, {0, -50}}
	tr.Update(s, at.Add(time.Second), time.Time{}, cfg)
	if e := tr.World.Estimate; e.Method != "perimeter fit" || e.Center != (point{0, 0}) || math.Abs(e.Radius-50) > 0.1 {
		t.Fatal(e)
	}
}
func TestTrapReactivationAndBallBounce(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 21, Walls: []point{{3, 5}}, Traps: []game.VisibleTrap{{Type: "ball", Position: point{1, 5}, Facing: game.Right, Active: true}},
		TrapEvents: []game.TrapEvent{{Type: "hatch", Position: point{5, 5}}, {Type: "teleport", Position: point{6, 6}}}}
	for x := -3; x <= 2; x++ {
		s.Cells = append(s.Cells, point{x, 5})
	}
	frame(&tr, s)
	for _, p := range []point{{5, 5}, {6, 6}} {
		if tr.World.TrapsKnown[p].ActiveAgainTurn != 25 || tr.World.Hazard(p, 0) {
			t.Fatal("trap fired N=20", p)
		}
	}
	for _, p := range []point{{1, 5}, {2, 5}, {0, 5}, {-1, 5}, {-2, 5}, {-3, 5}} {
		if tr.World.BallDangerHard[p] == 0 {
			t.Fatal("ball missing", p)
		}
	}
	if tr.World.BallDangerHard[point{3, 5}] > 0 || tr.World.BallDangerHard[point{-4, 5}] > 0 {
		t.Fatal("ball crossed wall or exceeded six steps")
	}
	s.TrapEvents = nil
	s.Traps[0].Active = false
	s.TurnNo = 24
	frame(&tr, s)
	if tr.World.Hazard(point{5, 5}, 0) || !tr.World.Hazard(point{1, 5}, 0) || tr.World.Hazard(point{1, 5}, 1) {
		t.Fatal("premature hazard at N+4")
	}
	s.TurnNo++
	frame(&tr, s)
	if !tr.World.Hazard(point{5, 5}, 0) || !tr.World.Hazard(point{6, 6}, 0) {
		t.Fatal("must be active on N+5")
	}
}
func TestBallSixStepsOnOpenFloor(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Traps: []game.VisibleTrap{{Type: "ball", Facing: game.Right, Active: true}}}
	for x := 0; x <= 6; x++ {
		s.Cells = append(s.Cells, point{x, 0})
	}
	frame(&tr, s)
	for x := 0; x <= 6; x++ {
		if tr.World.BallDangerHard[point{x, 0}] == 0 {
			t.Fatalf("missing ball at x=%d", x)
		}
	}
	if len(tr.World.BallDangerHard) != 7 || tr.World.BallDangerHard[point{7, 0}] > 0 {
		t.Fatal(tr.World.BallDangerHard)
	}
}

func TestImmuneEnemyCanDash(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 1, Enemy: []game.EnemyMouse{{Mouse: game.Mouse{Facing: game.Right, ImmunityTurns: 3}}}}
	frame(&tr, s)
	if !tr.World.DashDanger[point{1, 0}] {
		t.Fatal("missed dash from immune enemy")
	}
	s.TurnNo++
	s.Enemy[0].DashCooldown = 1
	frame(&tr, s)
	if len(tr.World.DashDanger) != 0 {
		t.Fatal("dash on cooldown")
	}
}

func TestHiddenTrapLogsAndRoundDeduplication(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 21}
	frame(&tr, s)
	logs := []api.LogMessage{
		{Time: "one", Message: "ЛЮК сработал [703 819]"},
		{Time: "two", Message: "Teleport from [-7, 12] to [90, 80]"},
		{Time: "three", Message: "Hatch fired at [3, -4]"},
		{Time: "four", Message: "Телепорт [1 9]"},
		{Message: "hatch without coordinates"},
		{Message: "mouse walks to [0 0]"},
		{Message: "mouse teleported to [99, 99]"},
		{Message: "мышь телепортирована в [55 55]"},
	}
	tr.ApplyLogs(logs)
	want := map[point]string{{703, 819}: "hatch", {-7, 12}: "teleport", {3, -4}: "hatch", {1, 9}: "teleport"}
	check := func(again int) {
		t.Helper()
		if len(tr.World.TrapsKnown) != len(want) {
			t.Fatal(tr.World.TrapsKnown)
		}
		for p, kind := range want {
			if tr.World.TrapsKnown[p] != (game.Trap{Type: kind, ActiveAgainTurn: again}) {
				t.Fatal(p, tr.World.TrapsKnown[p])
			}
		}
	}
	check(0)
	s.TurnNo = 27
	frame(&tr, s)
	tr.ApplyLogs(logs)
	check(0)
	tr.ApplyLogs([]api.LogMessage{{Time: "later", Message: logs[0].Message}})
	if tr.World.TrapsKnown[point{703, 819}].ActiveAgainTurn != 0 {
		t.Fatal("new firing at the same cell was lost")
	}
	s.RoundID, s.TurnNo = "next", 2
	frame(&tr, s)
	tr.ApplyLogs(logs)
	check(0)
}

func TestOldTrapFirstSeenInLogsKeepsOriginalCooldown(t *testing.T) {
	var tr Tracker
	p := point{3, 7}
	s := game.Snapshot{RoundID: "r", TurnNo: 20}
	frame(&tr, s)
	s.TurnNo++
	s.TrapEvents = []game.TrapEvent{{Position: p, Type: "hatch"}}
	frame(&tr, s)
	s.TurnNo, s.TrapEvents = 27, nil
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(20500 * time.Millisecond).Format(time.RFC3339Nano), Message: "hatch [3 7]"}})
	if tr.World.TrapsKnown[p].ActiveAgainTurn != 25 || !tr.World.Hazard(p, 0) {
		t.Fatal("an old firing in the rolling log postponed an active trap", tr.World.TrapsKnown[p])
	}
}

func TestHiddenTrapMoveFallbackUsesEntrance(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 10}
	frame(&tr, s)
	hatch, entry, destination, realEntry := point{2, 3}, point{4, 5}, point{100, 200}, point{7, 3}
	tr.Remember(game.Command{RoundID: "r", TurnNo: 10, Mice: []game.MouseAction{
		{ID: "warp", Path: []point{{3, 5}, entry}}, {ID: "event", Path: []point{{8, 3}}},
	}})
	s.TurnNo++
	s.Moves = []game.MoveResult{
		{MouseID: "fall", Reason: "trap", Position: &hatch},
		{MouseID: "warp", Reason: "teleport", Steps: 2, Position: &destination},
		{MouseID: "no-path", Reason: "teleport", Position: &destination},
		{MouseID: "event", Reason: "teleport", Position: &destination},
		{MouseID: "ball", Reason: "trap", Position: &destination},
	}
	s.TrapEvents = []game.TrapEvent{{MouseID: "event", Type: "teleport", Position: realEntry}, {MouseID: "ball", Type: "ball", Position: destination}}
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(10500 * time.Millisecond).Format(time.RFC3339Nano), Message: "mouse fall fell into a hatch"}, {Time: at.Add(10500 * time.Millisecond).Format(time.RFC3339Nano), Message: "mouse warp teleported to [100 200]"}, {Message: "mouse ball was crushed by a rolling ball"}})
	want := map[point]string{entry: "teleport", realEntry: "teleport", hatch: "hatch"}
	if len(tr.World.TrapsKnown) != len(want) {
		t.Fatal(tr.World.TrapsKnown)
	}
	for p, kind := range want {
		if tr.World.TrapsKnown[p] != (game.Trap{Type: kind, ActiveAgainTurn: 15}) {
			t.Fatal(p, tr.World.TrapsKnown)
		}
	}
}
func TestLootVisibilityAgingAndRoundReset(t *testing.T) {
	var tr Tracker
	a, b := point{1, 1}, point{2, 2}
	s := game.Snapshot{RoundID: "a", TurnNo: 10, Cells: []point{a, b}, Coins: []game.LootStack{{1, 1, 7}}, Cheese: []game.LootStack{{2, 2, 2}},
		Boots: []point{a}, Belts: []point{a}, Armors: []point{b}, Caps: []point{b}, Bags: []game.LootBag{{Position: a, Coins: 2, Belt: 1}}}
	frame(&tr, s)
	if l := tr.World.Loot[a]; l.Coins != 9 || l.Belt != 2 || !l.Bag || l.LastSeenTurn != 10 {
		t.Fatal(l)
	}
	frame(&tr, game.Snapshot{RoundID: "a", TurnNo: 11, Cells: []point{a}})
	if _, exists := tr.World.Loot[a]; exists {
		t.Fatal("visible depleted loot retained")
	}
	if l := tr.World.Loot[b]; l.Cheese != 2 || l.LastSeenTurn != 10 {
		t.Fatal("fog erased loot", l)
	}
	frame(&tr, game.Snapshot{RoundID: "b", TurnNo: 1})
	if len(tr.World.Grid) != 0 || len(tr.World.Loot) != 0 || tr.World.Estimate.Method != "prior center" || tr.World.Expedition.Score != 0 {
		t.Fatal("round was not reset")
	}
}
func TestExitEvidenceLossesAndExpeditionPace(t *testing.T) {
	var tr Tracker
	a, b, c := mouse("a", point{2, 2}, 3), mouse("b", point{3, 2}, 1), mouse("c", point{4, 2}, 1)
	nearOrigin(&tr, game.Snapshot{RoundID: "same", TurnNo: 0, Mice: []game.Mouse{a, b, c}})
	exit := point{1, 2}
	tr.Remember(game.Command{RoundID: "same", TurnNo: 0, Mice: []game.MouseAction{{ID: "a", Path: []point{exit}}}})
	if !nearOrigin(&tr, game.Snapshot{RoundID: "same", TurnNo: 1, Mice: []game.Mouse{b, c}}) {
		t.Fatal("no logs trigger")
	}
	w := &tr.World
	if e := w.Expedition; w.Grid[exit].Kind != game.ExitCandidate || e.PendingDisappearances != 1 || e.Score != 0 || e.Evacuated != 0 || e.DeliveredCoins != 0 {
		t.Fatal(w.Grid[exit], w.Expedition)
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse aa evacuated"}, {Message: "mouse a evacuated", Time: at.Add(-time.Hour).Format(time.RFC3339)}})
	if len(w.Confirmed) != 0 {
		t.Fatal("unrelated or stale log confirmed exit")
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse a evacuated at [1 2] with 3 coins"}})
	if e := w.Expedition; w.Grid[exit].Kind != game.ExitConfirmed || len(w.Confirmed) != 1 || len(w.Candidates) != 0 ||
		e.Score != 46 || e.DeliveredCoins != 3 || e.Evacuated != 1 || e.PendingDisappearances != 0 {
		t.Fatal("confirmation failed")
	}
	alive := false
	s := game.Snapshot{RoundID: "same", TurnNo: 2, Moves: []game.MoveResult{{MouseID: "b", Reason: "dead", Alive: &alive}, {MouseID: "c", Reason: "recalled"}}}
	if nearOrigin(&tr, s) || nearOrigin(&tr, s) {
		t.Fatal("death/recall requested evacuation log")
	}
	e := w.Expedition
	if e.Losses != 2 || e.Completed != 1 || e.Score != 45 || e.AverageTurns != 2 || e.Rate != 45.0/7 || e.NetPer100 != 2250 {
		t.Fatal(e)
	}
	nearOrigin(&tr, game.Snapshot{RoundID: "same", TurnNo: 7, Mice: []game.Mouse{mouse("fresh", point{7, 5}, 0)}})
	if e := w.Expedition; e.Number != 2 || e.Losses != 0 || e.Score != 45 || e.Rate == 0 {
		t.Fatal(e)
	}
}
func TestRepeatedDisappearancesWaitForExplicitExit(t *testing.T) {
	var tr Tracker
	exit := point{0, 0}
	s := game.Snapshot{RoundID: "r", TurnNo: 8, Mice: []game.Mouse{mouse("a", point{2, 2}, 1), mouse("b", point{3, 3}, 2), mouse("c", point{4, 4}, 1)}}
	nearOrigin(&tr, s)
	yes := true
	s.TurnNo++
	s.Mice = s.Mice[1:]
	s.Moves = []game.MoveResult{{MouseID: "a", Position: &exit, Alive: &yes}}
	if !nearOrigin(&tr, s) {
		t.Fatal("expected candidate from moves.position")
	}
	if e := tr.World.Expedition; e.Score != 0 || e.Evacuated != 0 || e.PendingDisappearances != 1 {
		t.Fatal(e)
	}
	s.TurnNo++
	s.Mice = nil
	s.Moves = []game.MoveResult{{MouseID: "b", Position: &exit}, {MouseID: "c", Position: &exit}}
	s.TrapEvents = []game.TrapEvent{{Type: "teleport", MouseID: "c"}}
	nearOrigin(&tr, s)
	if e := tr.World.Expedition; len(tr.World.Confirmed) != 0 || e.Evacuated != 0 ||
		e.PendingDisappearances != 3 || e.Score != 0 || e.DeliveredCoins != 0 {
		t.Fatal("two disappearances alone confirmed an exit", e, tr.World.Confirmed)
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse a evacuated at [0 0]"}, {Message: "mouse c died at [4 4]"}})
	if e := tr.World.Expedition; e.Evacuated != 2 || e.DeliveredCoins != 3 || e.PendingDisappearances != 0 {
		t.Fatal(e)
	}
	s.TurnNo += 5
	s.TrapEvents, s.Moves = nil, nil
	s.Mice = []game.Mouse{mouse("d", point{8, 8}, 4)}
	nearOrigin(&tr, s)
	s.TurnNo++
	s.Mice = nil
	s.Moves = []game.MoveResult{{MouseID: "d", Position: &exit}}
	nearOrigin(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse d evacuated at [0, 0]"}})
	if e := tr.World.Expedition; e.Evacuated != 1 || e.DeliveredCoins != 4 || e.PendingDisappearances != 0 || e.Score != 107 || tr.CoinsDelivered != 7 {
		t.Fatal("delivery at confirmed exit", e)
	}
}

func TestLateEvacuationCreditsOriginalTripBeforeItsPenalty(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 2, Mice: []game.Mouse{mouse("a", point{1, 0}, 5), mouse("b", point{2, 0}, 3)}}
	frame(&tr, s)
	exit := point{0, 0}
	s.TurnNo++
	s.Mice = nil
	s.Moves = []game.MoveResult{{MouseID: "a", Position: &exit}, {MouseID: "b", Reason: "dead"}}
	frame(&tr, s)
	if e := tr.World.Expedition; e.Score != 0 || e.Rate != 0 || e.PendingDisappearances != 1 {
		t.Fatal(e)
	}
	s.TurnNo += 5
	s.Mice, s.Moves = []game.Mouse{mouse("fresh", point{10, 10}, 1)}, nil
	frame(&tr, s)
	if tr.PendingDisappearances() != 1 || tr.CoinsDelivered != 0 {
		t.Fatal("previous trip still has one unresolved disappearance")
	}
	logs := []api.LogMessage{{Time: at.Add(3 * time.Second).Format(time.RFC3339), Message: "mouse a evacuated"}}
	tr.ApplyLogs(logs)
	tr.ApplyLogs(logs)
	if e := tr.World.Expedition; e.Number != 2 || e.Score != 75 || e.Rate != 75.0/6 || e.NetPer100 != 1250 ||
		e.PendingDisappearances != 0 || e.Evacuated != 0 || e.DeliveredCoins != 0 || tr.PendingDisappearances() != 0 || tr.CoinsDelivered != 5 {
		t.Fatal(e)
	}
}
func TestBlockedSpawnUsesFirstUnexecutedStep(t *testing.T) {
	var tr Tracker
	a := mouse("a", point{1, 0}, 2)
	s := game.Snapshot{RoundID: "r", TurnNo: 6, Mice: []game.Mouse{a}}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: "r", TurnNo: 6, Mice: []game.MouseAction{{ID: "a", Path: []point{{2, 0}, {3, 0}, {4, 0}}}}})
	s.TurnNo++
	s.Mice[0].Position = point{2, 0}
	s.Moves = []game.MoveResult{{MouseID: "a", Steps: 1, Position: &s.Mice[0].Position, Reason: "spawn"}}
	frame(&tr, s)
	if tr.World.Grid[point{3, 0}].Kind != game.Spawn || tr.World.Grid[point{2, 0}].Kind == game.Spawn {
		t.Fatal("marked wrong spawn cell")
	}
}

func TestSpawnExitImmunityAndIndependentPerimeter(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", Size: &[2]int{11, 11}, TurnNo: 0, Mice: []game.Mouse{mouse("m", point{0, 0}, 0)}, Cells: []point{{0, 0}, {1, 0}, {2, 0}, {3, 0}}}
	frame(&tr, s)
	s.TurnNo++
	s.Mice[0].Position = point{1, 0}
	frame(&tr, s)
	if tr.World.Grid[point{1, 0}].Kind != game.Spawn {
		t.Fatal("missed movement inside starting room")
	}
	s.TurnNo++
	s.Mice[0].Position = point{2, 0}
	s.Mice[0].ImmunityTurns = 5
	frame(&tr, s)
	s.TurnNo++
	s.Mice[0].Position = point{3, 0}
	s.Mice[0].ImmunityTurns = 0
	frame(&tr, s)
	if tr.World.Grid[point{3, 0}].Kind != game.Floor {
		t.Fatal("expired immunity created a false spawn")
	}
	// Three actual sites suffice even with no mouth observed and a bad prior.
	tr = Tracker{}
	for i, p := range []point{{50, 0}, {0, 50}, {-50, 0}} {
		frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i * 8, Mice: []game.Mouse{mouse(string(rune('a'+i)), p, 0)}, Cells: []point{p}})
		observeRoom(&tr, game.DefaultConfig(), p)
		frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i*8 + 1})
	}
	if e := tr.World.Estimate; !e.Valid || e.Center != (point{0, 0}) || math.Abs(e.Radius-50) > .01 {
		t.Fatal(e)
	}
}
func TestAmbiguousInactiveMouseRequestsExitEvidence(t *testing.T) {
	var tr Tracker
	nearOrigin(&tr, game.Snapshot{RoundID: "r", TurnNo: 10, Mice: []game.Mouse{mouse("m", point{0, 1}, 2)}})
	p := point{0, 0}
	alive := false
	trigger := nearOrigin(&tr, game.Snapshot{RoundID: "r", TurnNo: 11, Moves: []game.MoveResult{{MouseID: "m", Alive: &alive, Position: &p, Completed: true}}})
	if !trigger || tr.World.Grid[p].Kind != game.ExitCandidate || tr.World.Expedition.Losses != 0 {
		t.Fatal(tr.World.Expedition)
	}
}

func TestConfiguredPriorUntilExitConfirmation(t *testing.T) {
	var tr Tracker
	cfg := game.DefaultConfig()
	center := point{450, 450}
	cfg.PriorCenter, cfg.InitialRadius = &center, 450
	s := game.Snapshot{RoundID: "first", TurnNo: 10, Mice: []game.Mouse{mouse("m", point{529, 891}, 0)},
		Cells: []point{{529, 891}, {529, 890}, {529, 889}}}
	update := func() { tr.Update(s, at.Add(time.Duration(s.TurnNo)*time.Second), time.Time{}, cfg) }
	update()
	observeRoom(&tr, cfg, s.Mice[0].Position)
	want := game.Estimate{Valid: true, Center: center, Radius: 450, Method: "prior center"}
	if tr.World.Estimate != want {
		t.Fatal(tr.World.Estimate)
	}
	s.TurnNo++
	cfg.PriorCenter = nil
	update()
	if e := tr.World.Estimate; e.Method != "spawn corridor" || e.Center != (point{529, 441}) {
		t.Fatal("prior removed by hot reload", e)
	}
	cfg.PriorCenter = &center
	exit := point{448, 452}
	s.TurnNo++
	s.Mice, s.Moves = nil, []game.MoveResult{{MouseID: "m", Position: &exit}}
	update()
	if tr.World.Estimate != want || tr.PendingDisappearances() != 1 {
		t.Fatal("unconfirmed candidate displaced the prior", tr.World.Estimate)
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse m evacuated at [448 452]"}})
	if tr.World.Estimate.Center != exit || tr.World.Estimate.Method != "confirmed exit" || tr.PendingDisappearances() != 0 {
		t.Fatal(tr.World.Estimate)
	}
	s = game.Snapshot{RoundID: "second", TurnNo: 1}
	update()
	if tr.World.Estimate.Center != center || tr.World.Estimate.Method != "prior center" || len(tr.World.Confirmed) != 0 {
		t.Fatal("previous round confirmation displaced prior", tr.World.Estimate)
	}
}

func TestApplyRealServerLogMessages(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "live", TurnNo: 20}
	frame(&tr, s)
	s.TurnNo++
	frame(&tr, s)
	const id = "5b35a094-e7a9-4f0a-8cb4-e8b742f7fb6c"
	lines := []string{
		"mouse " + id + " teleported [117 719] -> [111 723]",
		"mouse " + id + " fell into a hatch at [125 715] and took damage 50 (HP 50/100)",
		"mouse " + id + " hit by rolling ball, damage 75 (HP 25/100)",
		"mouse " + id + " was hit in the side for 30 from [107 717] (HP 70)",
	}
	var msgs []api.LogMessage
	for i, msg := range lines {
		msgs = append(msgs, api.LogMessage{Time: at.Add(20*time.Second + time.Duration(i+1)*time.Millisecond).Format(time.RFC3339Nano), Message: msg})
	}
	tr.ApplyLogs(msgs)
	s.TurnNo = 26
	frame(&tr, s)
	tr.ApplyLogs(msgs)
	traps := tr.World.TrapsKnown
	if len(traps) != 2 || traps[point{117, 719}] != (game.Trap{Type: "teleport", ActiveAgainTurn: 25}) ||
		traps[point{125, 715}] != (game.Trap{Type: "hatch", ActiveAgainTurn: 25}) {
		t.Fatal("entrances and N+5 cooldown", traps)
	}
	if counts := tr.DamageEvents; counts != (DamageEvents{Ball: 1, Hatch: 1, Teleport: 1, Enemy: 1}) {
		t.Fatal("rolling log counted twice or event missed", counts)
	}
	losses := []api.LogMessage{
		{Message: "mouse a died in spawn"}, {Message: "mouse b was recalled"},
		{Message: "mouse c was killed by a hit"}, {Message: "mouse c died at [107 717]"},
		{Message: "mouse d respawned"}, {Message: "mouse e path was blocked by spawn"},
	}
	tr.ApplyLogs(losses)
	tr.ApplyLogs(losses)
	if counts := tr.LossEvents; counts != (LossEvents{Spawn: 1, Recall: 1, Enemy: 1}) || tr.DamageEvents.Enemy != 1 {
		t.Fatal("loss attribution", counts, tr.DamageEvents)
	}
	frame(&tr, game.Snapshot{RoundID: "next"})
	if tr.DamageEvents != (DamageEvents{}) || tr.LossEvents != (LossEvents{}) {
		t.Fatal("event counters leaked into the next round")
	}
}

func TestLootStackAmountsReachWorld(t *testing.T) {
	var s game.Snapshot
	if err := json.Unmarshal([]byte(`{"roundId":"r","coins":[[438,16],[3,4,5],[5,6,0]],"cheese":[[485,20],[3,4,2],[5,6,-1]]}`), &s); err != nil {
		t.Fatal(err)
	}
	var tr Tracker
	frame(&tr, s)
	for pos, want := range map[point]game.Pocket{{438, 16}: {Coins: 1}, {485, 20}: {Cheese: 1}, {3, 4}: {Coins: 5, Cheese: 2}, {5, 6}: {Coins: 1, Cheese: 1}} {
		if got := tr.World.Loot[pos].Pocket; got != want {
			t.Fatal(pos, got, want)
		}
	}
}

func TestTerminalTrapAndPendingLogEvidence(t *testing.T) {
	center, remote := point{455, 455}, point{483, 40}
	no := false
	for _, tc := range []struct {
		name, reason, msg string
		pos               point
		candidate, loss   bool
	}{
		{"fatal hatch", "trap", "", remote, false, true},
		{"died near center", "", "mouse a died at [455 455]", center, true, true},
		{"late killed", "", "mouse a was killed by an enemy", center, true, true},
		{"late crushed", "", "mouse a was crushed", center, true, true},
		{"died outside", "", "mouse a died at [483 40]", remote, false, true},
		{"explicit remote evacuation", "", "mouse a evacuated at [483 40]", remote, false, false},
		{"radius boundary", "", "mouse a was crushed", point{527, 551}, true, true},
		{"past radius boundary", "", "mouse a was crushed", point{528, 551}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tr Tracker
			frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{mouse("a", tc.pos, 3)}})
			logs := frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 2, Moves: []game.MoveResult{{MouseID: "a", Position: &tc.pos, Reason: tc.reason, Alive: &no}}})
			w := &tr.World
			if candidate := w.Grid[tc.pos].Kind == game.ExitCandidate; candidate != tc.candidate {
				t.Fatal(w.Candidates)
			}
			if tc.msg != "" {
				if !logs || tr.PendingDisappearances() != 1 || w.Expedition.Losses != 0 {
					t.Fatal("premature outcome", w.Expedition)
				}
				tr.ApplyLogs([]api.LogMessage{{Message: "mouse unrelated died at [455 455]"}})
				if tr.PendingDisappearances() != 1 {
					t.Fatal("wrong victim")
				}
				line := []api.LogMessage{{Message: tc.msg}}
				tr.ApplyLogs(line)
				tr.ApplyLogs(line)
			}
			if tr.PendingDisappearances() != 0 || w.Expedition.PendingDisappearances != 0 {
				t.Fatal(w.Expedition)
			}
			if tc.loss {
				if w.Expedition.Losses != 1 || len(w.Confirmed)+len(w.Candidates) != 0 || w.Grid[tc.pos].Kind == game.ExitCandidate {
					t.Fatal(w.Expedition, w.Candidates)
				}
			} else if w.Expedition.DeliveredCoins != 3 || len(w.Confirmed) != 1 || w.Confirmed[0] != tc.pos {
				t.Fatal(w.Expedition, w.Confirmed)
			}
		})
	}
}

func TestCollisionAndDirectSightRepair(t *testing.T) {
	var tr Tracker
	q := point{456, 455}
	s := game.Snapshot{RoundID: "r", TurnNo: 8, Mice: []game.Mouse{mouse("a", point{455, 455}, 1)}}
	frame(&tr, s)
	for _, reason := range []string{"collision", "trap", "wall", "wall"} {
		tr.Remember(game.Command{RoundID: "r", TurnNo: s.TurnNo, Mice: []game.MouseAction{{ID: "a", Path: []point{q}}}})
		s.TurnNo++
		s.Moves = []game.MoveResult{{MouseID: "a", Reason: reason, Steps: 0, Requested: 1}}
		if s.TurnNo == 12 {
			s.Cells = []point{q}
		}
		frame(&tr, s)
		if got := tr.World.Grid[q].Kind; (got == game.Wall) != (s.TurnNo == 11) || s.TurnNo == 12 && got != game.Floor {
			t.Fatal(reason, s.TurnNo, got)
		}
	}
}

func TestSurveyOverridesPriorBeyondForty(t *testing.T) {
	for _, dx := range []int{40, 41} {
		var tr Tracker
		center := point{455 + dx, 455}
		for i, offset := range []point{{100, 0}, {0, 100}, {-100, 0}} {
			p := center.Add(offset)
			frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i * 8, Mice: []game.Mouse{mouse("spawn", p, 0)}})
			observeRoom(&tr, game.DefaultConfig(), p)
			frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i*8 + 1})
		}
		got := tr.World.Estimate
		if dx > 40 && (got.Center != center || got.Method != "perimeter fit") ||
			dx == 40 && got.Method != "prior center" || math.Abs(got.Radius-100) > 0.01 {
			t.Fatal(dx, got)
		}
	}
}

func TestLateDeathAffectsOriginalTripOnce(t *testing.T) {
	var tr Tracker
	pos := point{455, 455}
	no := false
	frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 1, Mice: []game.Mouse{mouse("lost", pos, 5), mouse("delivered", pos.Add(point{1, 0}), 4)}})
	frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 2, Moves: []game.MoveResult{
		{MouseID: "lost", Alive: &no, Position: &pos}, {MouseID: "delivered", Alive: &no, Position: &pos},
	}})
	frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 7, Mice: []game.Mouse{mouse("new", pos, 1)}})
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse delivered evacuated at [455 455]"}})
	if tr.World.Expedition.Score != 61 || tr.PendingDisappearances() != 1 {
		t.Fatal(tr.World.Expedition)
	}
	logs := []api.LogMessage{{Message: "lost was killed by mouse new"}, {Message: "mouse lost died at [455 455]"}}
	tr.ApplyLogs(logs)
	tr.ApplyLogs(logs)
	if e := tr.World.Expedition; e.Score != 60 || e.Losses != 0 || tr.PendingDisappearances() != 0 || e.PendingDisappearances != 0 {
		t.Fatal(e)
	}
}

func TestSilentDisappearanceOnConfirmedExitWaitsForLogs(t *testing.T) {
	var tr Tracker
	pos := point{455, 455}
	frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 1, EvacuationCells: []point{pos}, Mice: []game.Mouse{mouse("m", pos, 3)}})
	no := false
	if !frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 2, Moves: []game.MoveResult{{MouseID: "m", Alive: &no, Position: &pos}}}) || tr.PendingDisappearances() != 1 || tr.CoinsDelivered != 0 {
		t.Fatal(tr.World.Expedition)
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "died at [455 455]"}})
	if tr.PendingDisappearances() != 0 || tr.World.Expedition.Losses != 1 || tr.CoinsDelivered != 0 {
		t.Fatal(tr.World.Expedition)
	}
}

func TestIncompatiblePerimeterDiscardsInheritedConfirmation(t *testing.T) {
	var tr Tracker
	old := point{455, 455}
	tr.World.RoundID = "previous"
	tr.World.Confirmed = []point{old}
	center := point{90, 90}
	for i, offset := range []point{{50, 0}, {0, 50}, {-50, 0}} {
		frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i * 8, Mice: []game.Mouse{mouse("spawn", center.Add(offset), 0)}})
		observeRoom(&tr, game.DefaultConfig(), center.Add(offset))
		frame(&tr, game.Snapshot{RoundID: "r", TurnNo: i*8 + 1})
	}
	if w := &tr.World; len(w.Confirmed) != 0 || w.Estimate.Center != center || w.Estimate.Method != "perimeter fit" || w.Grid[old].Kind == game.ExitConfirmed {
		t.Fatal(w.Confirmed, w.Estimate)
	}
}
