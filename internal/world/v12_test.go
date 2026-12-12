package world

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func TestVisibleEvacuationCellsConfirmBeforeAnyLanding(t *testing.T) {
	raw := []byte(`{"roundId":"native","turnNo":2,"size":[81,61],"evacuationCells":[[38,29],[38,28],[38,28]],"cells":[[42,32],[37,28]]}`)
	var s api.ArenaResp
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if keys, err := api.UnknownKeys(raw, s); err != nil || keys == nil || len(keys) != 0 || len(s.EvacuationCells) != 3 {
		t.Fatal(keys, err, s.EvacuationCells)
	}
	var tr Tracker
	frame(&tr, game.Snapshot{RoundID: "native", TurnNo: 1, Size: s.Size})
	w := &tr.World
	if len(w.Confirmed) != 0 {
		t.Fatal("size alone confirmed an unseen exit", w.Confirmed)
	}
	tr.confirmLogged(point{34, 28}) // Direct arena geometry supersedes an incompatible log.
	frame(&tr, s)
	want := []point{{38, 28}, {38, 29}}
	if !slices.Equal(w.Confirmed, want) || w.Grid[point{34, 28}].Kind == game.ExitConfirmed ||
		w.Estimate.Center != (point{40, 30}) || w.Estimate.Radius != 30 ||
		!slices.Equal(w.Candidates, []point{{42, 32}}) || tr.CoinsDelivered != 0 || w.Expedition.Evacuated != 0 {
		t.Fatal(w.Confirmed, w.Candidates, w.Estimate, w.Expedition)
	}
	for _, p := range want {
		if c := w.Grid[p]; c.Kind != game.ExitConfirmed || c.LastSeenTurn != 2 {
			t.Fatal(p, c)
		}
	}
	version := w.GridVersion
	s.TurnNo++
	frame(&tr, s)
	s.TurnNo++
	s.Size, s.EvacuationCells = nil, nil
	frame(&tr, s)
	if w.GridVersion != version || !slices.Equal(w.Confirmed, want) || w.Estimate.Center != (point{40, 30}) {
		t.Fatal("repeated or hidden exit", w.Confirmed, w.Estimate)
	}
	frame(&tr, game.Snapshot{RoundID: "other", Size: &[2]int{101, 101}})
	if len(w.Confirmed) != 0 || w.Estimate.Center != (point{50, 50}) {
		t.Fatal("exit survived a change of dimensions", w.Confirmed, w.Estimate)
	}
}

func TestVisibleEvacuationCellsBeforeSize(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "partial", TurnNo: 1, EvacuationCells: []point{{38, 28}}}
	frame(&tr, s)
	w := &tr.World
	if !w.Estimate.Valid || w.Estimate.Center != (point{38, 28}) || w.Estimate.Radius != game.DefaultConfig().InitialRadius ||
		!slices.Equal(w.Confirmed, s.EvacuationCells) {
		t.Fatal(w.Estimate, w.Confirmed)
	}
	s.TurnNo, s.EvacuationCells, s.Size = 2, nil, &[2]int{81, 61}
	frame(&tr, s)
	if w.Estimate.Center != (point{40, 30}) || !slices.Equal(w.Confirmed, []point{{38, 28}}) {
		t.Fatal(w.Estimate, w.Confirmed)
	}
}

func TestRepeatedPollAddsNativeGeometryOnly(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "late", TurnNo: 3, Mice: []game.Mouse{mouse("a", point{9, 7}, 2)}}
	frame(&tr, s)
	tr.confirmLogged(point{36, 28})
	trip := tr.World.Expedition
	s.EvacuationCells = []point{{38, 28}}
	frame(&tr, s)
	s.Size, s.EvacuationCells = &[2]int{81, 61}, nil
	frame(&tr, s)
	w := &tr.World
	if w.Estimate.Center != (point{40, 30}) || !slices.Equal(w.Confirmed, []point{{38, 28}}) ||
		w.Grid[point{36, 28}].Kind == game.ExitConfirmed || w.Expedition != trip || len(tr.arenaTimes) != 1 {
		t.Fatal(w.Estimate, w.Confirmed, w.Expedition, tr.arenaTimes)
	}
}

func TestKnownBallBounceProjectsNextSweepOnlyFromSight(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "bounce", TurnNo: 1, Cells: corridor(10, 20, 0), Walls: []point{{9, 0}},
		Traps: []game.VisibleTrap{ballAt(12, 0, game.Left, true)}}
	frame(&tr, s)
	w := &tr.World
	for _, q := range corridor(14, 20, 0) {
		if !w.NextBallSweep[q] {
			t.Fatal("missing projected return sweep", q, w.NextBallSweep)
		}
	}
	if len(w.NextBallSweep) != 7 || w.Hazard(point{18, 0}, 0) {
		t.Fatal("future sweep became a current obstacle", w.NextBallSweep)
	}
	s.TurnNo, s.Traps, s.Cells = 2, nil, nil
	frame(&tr, s)
	if len(w.NextBallSweep) != 0 {
		t.Fatal("invisible ball retained a definite second sweep")
	}
	s.RoundID, s.Cells, s.Traps = "uncertain", []point{{12, 0}}, []game.VisibleTrap{ballAt(12, 0, game.Left, true)}
	frame(&tr, s)
	if len(w.NextBallSweep) != 0 {
		t.Fatal("next sweep projected through unseen walls", w.NextBallSweep)
	}
}

func TestT726TeleportUsesLastExecutedStep(t *testing.T) {
	// 18516-6b9e20: accepted T725 command, T726 move, and logged entrance.
	const id = "90ce479f-fec8-47b1-8654-996f1b476501"
	path := []point{{82, 308}, {83, 308}, {84, 308}, {85, 308}, {86, 308}}
	dest := point{82, 311}
	var tr Tracker
	s := game.Snapshot{RoundID: "18516-6b9e20", TurnNo: 725}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: 725, Mice: []game.MouseAction{{ID: id, Path: path}}})
	s.TurnNo++
	s.Moves = []game.MoveResult{{MouseID: id, Reason: "teleport", Steps: 2, Position: &dest}}
	frame(&tr, s)
	if len(tr.World.TrapsKnown) != 0 {
		t.Fatal("unconfirmed teleport")
	}
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(725500 * time.Millisecond).Format(time.RFC3339Nano), Message: "mouse " + id + " teleported [83 308] -> [82 311]"}})
	if len(tr.World.TrapsKnown) != 1 || tr.World.TrapsKnown[path[1]].ActiveAgainTurn != 730 ||
		len(tr.World.OwnSafe) != 0 {
		t.Fatal(tr.World.TrapsKnown, tr.World.OwnSafe)
	}
}

func TestT45To63PatrolParkingAndCause(t *testing.T) {
	var tr Tracker
	hatch, park, death := point{79, 400}, point{72, 404}, point{107, 399}
	s := game.Snapshot{RoundID: "18517-ed7bbc", TurnNo: 45, Moves: []game.MoveResult{{MouseID: "a", Reason: "trap", Position: &hatch}}}
	frame(&tr, game.Snapshot{RoundID: s.RoundID, TurnNo: 44})
	frame(&tr, s)
	if len(tr.World.TrapsKnown) != 0 {
		t.Fatal("ambiguous stop became a hatch")
	}
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(45 * time.Second).Format(time.RFC3339Nano), Message: "mouse a fell into a hatch at [79 400] and died"}})
	s.TurnNo, s.Moves, s.Traps = 50, nil, []game.VisibleTrap{ballAt(72, 404, game.Left, false)}
	s.Cells = corridor(65, 75, 404)
	frame(&tr, s)
	w := &tr.World
	if !w.Hazard(park, 0) || w.Hazard(park, 1) || w.StepHazard(park, 0) || !w.BallDangerSoft[point{66, 404}] {
		t.Fatal(w.BallDangerHard, w.BallDangerSoft)
	}
	// Repeated observations followed by loss of sight in a known corridor.
	s.TurnNo, s.Traps, s.Cells = 52, []game.VisibleTrap{ballAt(95, 403, game.Left, true)}, corridor(4, 105, 403)
	frame(&tr, s)
	s.TurnNo, s.Traps = 53, []game.VisibleTrap{ballAt(89, 403, game.Left, true)}
	frame(&tr, s)
	s.Traps, s.Cells = nil, nil
	for turn := 54; turn <= 64; turn++ {
		s.TurnNo = turn
		s.Moves = nil
		if turn == 63 {
			s.Moves = []game.MoveResult{{MouseID: "b", Reason: "trap", Position: &death}}
		}
		frame(&tr, s)
		q := point{89 - (turn-53)*6, 403}
		if !w.BallDangerSoft[q] || w.BallDangerHard[q] != 0 {
			t.Fatalf("T%d: patrol at %v", turn, q)
		}
	}
	tr.ApplyLogs([]api.LogMessage{{Message: "mouse b was crushed by a rolling ball at [107 399]", Time: at.Add(63 * time.Second).Format(time.RFC3339Nano)}})
	if len(w.TrapsKnown) != 1 || w.TrapsKnown[hatch].Type != "hatch" || tr.LossEvents.Ball != 1 || len(tr.trapStops) != 0 {
		t.Fatal(w.TrapsKnown, tr.trapStops)
	}
}

func TestTrapConfirmationKeysMouseAndTurn(t *testing.T) {
	var tr Tracker
	a, b, c := point{1, 1}, point{2, 1}, point{3, 1}
	s := game.Snapshot{RoundID: "r", TurnNo: 10, Moves: []game.MoveResult{{MouseID: "x", Position: &a, Reason: "trap"}, {MouseID: "y", Position: &b, Reason: "trap"}}}
	frame(&tr, game.Snapshot{RoundID: s.RoundID, TurnNo: 9})
	frame(&tr, s)
	s.TurnNo, s.Moves = 11, []game.MoveResult{{MouseID: "x", Position: &c, Reason: "trap"}}
	frame(&tr, s)
	msg := func(id, cause string, turn int) api.LogMessage {
		return api.LogMessage{Message: "mouse " + id + " " + cause, Time: at.Add(time.Duration(turn) * time.Second).Format(time.RFC3339Nano)}
	}
	logs := []api.LogMessage{msg("x", "hit by rolling ball", 10), msg("y", "fell into a hatch", 10), msg("x", "fell into a hatch", 11)}
	tr.ApplyLogs(logs)
	tr.ApplyLogs(logs)
	if len(tr.World.TrapsKnown) != 2 || tr.World.TrapsKnown[b].ActiveAgainTurn != 14 || tr.World.TrapsKnown[c].ActiveAgainTurn != 15 {
		t.Fatal(tr.World.TrapsKnown)
	}
}

func TestAcceptedTrailsAndEnemyEvidence(t *testing.T) {
	var tr Tracker
	en := game.EnemyMouse{Mouse: mouse("e", point{10, 10}, 0)}
	s := game.Snapshot{RoundID: "r", TurnNo: 5, Mice: []game.Mouse{mouse("ok", point{0, 0}, 0), mouse("fall", point{0, 1}, 0)}, Enemy: []game.EnemyMouse{en}}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: "r", TurnNo: 5, Mice: []game.MouseAction{
		{ID: "ok", Path: []point{{1, 0}, {2, 0}}}, {ID: "fall", Path: []point{{1, 1}, {2, 1}}}}})
	pos, fall, bogus := point{2, 0}, point{2, 1}, point{8, 8}
	s.TurnNo = 6
	s.Mice[0].Position = pos
	s.Moves = []game.MoveResult{{MouseID: "ok", Steps: 2, Completed: true, Position: &pos}, {MouseID: "fall", Steps: 2, Reason: "trap", Position: &fall}, {MouseID: "unsent", Position: &bogus}}
	s.Enemy[0].Walked = []point{{11, 10}, {12, 10}}
	s.Enemy[0].Position = point{12, 10}
	frame(&tr, s)
	w := &tr.World
	if !reflect.DeepEqual(w.OwnSafe, map[point]bool{{1, 0}: true, {2, 0}: true}) || len(w.EnemySafe) != 2 {
		t.Fatal(w.OwnSafe, w.EnemySafe)
	}
	s.Moves = nil
	for i, tc := range []struct {
		p    point
		hp   int
		path []point
	}{{point{13, 10}, 75, []point{{13, 10}}}, {point{19, 10}, 75, []point{{14, 10}, {19, 10}}}, {point{20, 10}, 75, nil}} {
		s.TurnNo = 7 + i
		s.Enemy[0].Position, s.Enemy[0].HP, s.Enemy[0].Walked = tc.p, tc.hp, tc.path
		frame(&tr, s)
		if len(w.EnemySafe) != 2 || w.OwnSafe[bogus] {
			t.Fatal(i, w.EnemySafe, w.OwnSafe)
		}
	}
	w.EnemySafe[pos] = true
	rememberTrap(w, pos, "hatch", w.TurnNo)
	version := w.GridVersion
	tr.safe(w.OwnSafe, pos)
	tr.safe(w.EnemySafe, pos)
	tr.safe(w.OwnSafe, point{4, 0})
	if w.OwnSafe[pos] || w.EnemySafe[pos] || w.GridVersion != version {
		t.Fatal("cooldown or nav revision", w)
	}
	frame(&tr, game.Snapshot{RoundID: "next", TurnNo: 1})
	if len(w.OwnSafe)+len(w.EnemySafe) != 0 {
		t.Fatal("trails crossed rounds")
	}
}
