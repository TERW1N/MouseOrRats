package world

import (
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func Test18532HatchExecutedTurnAndAmbiguousStops(t *testing.T) {
	trap := point{240, 439}
	for _, capped := range []bool{false, true} {
		var tr Tracker
		m := mouse("courier", point{240, 438}, 7)
		m.HP = 75
		if capped {
			m.Equipment.Cap = 1
		}
		s := game.Snapshot{RoundID: "18532", TurnNo: 466, Mice: []game.Mouse{m}}
		frame(&tr, s)
		tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: 466, Mice: []game.MouseAction{{ID: m.ID, Path: []point{trap}}}})
		s.TurnNo++
		s.Mice[0].Position = trap
		s.Mice[0].Equipment.Cap = 0
		if !capped {
			s.Mice[0].HP = 25
		}
		s.Moves = []game.MoveResult{{MouseID: m.ID, Reason: "trap", Position: &trap, Steps: 1}}
		frame(&tr, s)
		w := &tr.World
		if _, ok := w.TrapsKnown[trap]; ok || !w.CautionAt(trap) || w.TempTrapCaution[trap] != 466 || w.OwnSafe[trap] {
			t.Fatal(capped, w.TempTrapCaution, w.TrapsKnown)
		}
		s.Moves = nil
		when := at.Add(466500 * time.Millisecond).Format(time.RFC3339Nano)
		if capped {
			tr.ApplyLogs([]api.LogMessage{{Time: when, Message: "mouse courier hit by rolling ball"}})
			if w.CautionAt(trap) || len(w.TrapsKnown) > 0 {
				t.Fatal("ball became a hatch")
			}
			continue
		}
		for turn := 468; turn <= 470; turn++ {
			s.TurnNo = turn
			if turn == 470 {
				s.Mice[0].Position = point{244, 439}
			}
			frame(&tr, s)
		}
		if !w.CautionDanger(s.Mice[0], trap) {
			t.Fatal("unconfirmed rearming window")
		}
		tr.ApplyLogs([]api.LogMessage{{Time: when, Message: "mouse courier fell into a hatch at [240 439]"}})
		if w.CautionAt(trap) || w.TrapsKnown[trap].ActiveAgainTurn != 471 || w.StepHazard(trap, 0) || !w.UnsafeStop(trap) {
			t.Fatal(w.TempTrapCaution, w.TrapsKnown)
		}
		// End to the north; pass through the hatch on substep four of seven.
		path := []point{{243, 439}, {242, 439}, {241, 439}, trap, {240, 438}, {240, 437}, {240, 436}}
		tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: 470, Mice: []game.MouseAction{{ID: m.ID, Path: path}}})
		s.TurnNo = 471
		s.Mice[0].Position = path[6]
		s.Moves = []game.MoveResult{{MouseID: m.ID, Completed: true, Steps: 7, Position: &path[6]}}
		frame(&tr, s)
		if !w.StepHazard(trap, 0) || w.OwnSafe[trap] || !w.OwnSafe[path[4]] || w.TrapsKnown[trap].ActiveAgainTurn != 471 {
			t.Fatal(w.TrapsKnown, w.OwnSafe)
		}
	}
}

func Test18532CleanOwnSafe(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		hp, steps               int
		completed, alive, clean bool
	}{
		{"T806 full path lost 75 HP", 25, 5, true, true, false},
		{"T809 five steps incomplete", 100, 5, false, true, false},
		{"dead even with all steps", 100, 5, true, false, false},
		{"unverified step count", 100, 4, true, true, false},
		{"accepted healthy full walk", 100, 5, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := []point{{712, 275}, {712, 274}, {712, 273}, {712, 272}, {711, 272}}
			var tr Tracker
			m := mouse("m", point{712, 276}, 0)
			s := game.Snapshot{RoundID: "18532", TurnNo: 806, Mice: []game.Mouse{m}}
			frame(&tr, s)
			tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: s.TurnNo, Mice: []game.MouseAction{{ID: m.ID, Path: path}}})
			s.TurnNo++
			s.Mice[0].Position = path[4]
			s.Mice[0].HP = tc.hp
			s.Moves = []game.MoveResult{{MouseID: m.ID, Position: &path[4], Steps: tc.steps, Completed: tc.completed, Alive: &tc.alive}}
			frame(&tr, s)
			for _, q := range path {
				if tr.World.OwnSafe[q] != tc.clean {
					t.Fatal(q, tr.World.OwnSafe)
				}
			}
		})
	}
}

func TestCohortDoesNotMergeSitesAcrossSolidWall(t *testing.T) {
	var tr Tracker
	a, b := point{10, 10}, point{12, 10}
	frame(&tr, game.Snapshot{RoundID: "r", TurnNo: 18})
	for y := 0; y < 21; y++ {
		tr.World.SetCell(point{11, y}, game.Cell{Kind: game.Wall})
	}
	tr.observeSpawn(a)
	tr.observeSpawn(b)
	tr.confirmCohort([]game.Mouse{mouse("a", a, 0), mouse("b", b, 0)})
	if tr.World.MouseSpawnGroup["a"] == tr.World.MouseSpawnGroup["b"] {
		t.Fatal(tr.sites)
	}
}

func TestCautionExpiresAndNewerStopSurvivesOldBallLog(t *testing.T) {
	var tr Tracker
	q := point{1, 1}
	s := game.Snapshot{RoundID: "r", TurnNo: 8}
	frame(&tr, s)
	for i := 9; i <= 10; i++ {
		s.TurnNo = i
		s.Moves = []game.MoveResult{{MouseID: "m", Reason: "trap", Position: &q}}
		frame(&tr, s)
	}
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(8500 * time.Millisecond).Format(time.RFC3339Nano), Message: "mouse m hit by rolling ball"}})
	if tr.World.TempTrapCaution[q] != 9 {
		t.Fatal("old ball cleared newer stop")
	}
	s.Moves = nil
	s.TurnNo = 21
	frame(&tr, s)
	if !tr.World.CautionAt(q) {
		t.Fatal("expired before N+12")
	}
	s.TurnNo++
	frame(&tr, s)
	if tr.World.CautionAt(q) || len(tr.World.TempTrapCaution) > 0 || len(tr.World.TrapsKnown) > 0 {
		t.Fatal("untyped stop persisted")
	}
}

func TestTypedTeleportUsesCommandEntry(t *testing.T) {
	var tr Tracker
	id := "courier"
	path := []point{{4, 5}, {5, 5}, {6, 5}}
	dest := point{11, 8}
	s := game.Snapshot{RoundID: "r", TurnNo: 46, Mice: []game.Mouse{mouse(id, point{3, 5}, 4)}}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: "r", TurnNo: 46, Mice: []game.MouseAction{{ID: id, Path: path}}})
	s.TurnNo++
	s.Mice[0].Position = dest
	s.Moves = []game.MoveResult{{MouseID: id, Reason: "teleport", Steps: 2, Position: &dest}}
	s.TrapEvents = []game.TrapEvent{{MouseID: id, Type: "teleport", Position: dest}}
	frame(&tr, s)
	w := &tr.World
	if len(w.TrapsKnown) != 1 || w.TrapsKnown[path[1]] != (game.Trap{Type: "teleport", ActiveAgainTurn: 51}) || w.CautionAt(path[1]) {
		t.Fatal(w.TrapsKnown, w.TempTrapCaution)
	}
}

func TestDelayedHatchLogAcrossPollingGap(t *testing.T) {
	var tr Tracker
	known, gap := point{10, 11}, point{12, 13}
	for _, turn := range []int{50, 51, 53, 54} {
		frame(&tr, game.Snapshot{RoundID: "gap", TurnNo: turn})
	}
	logTime := func(ms int) string { return at.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano) }
	tr.ApplyLogs([]api.LogMessage{
		{Time: logTime(50500), Message: "mouse a fell into a hatch at [10 11]"},
		{Time: logTime(51500), Message: "mouse b fell into a hatch at [12 13]"},
	})
	if tr.World.TrapsKnown[known].ActiveAgainTurn != 55 || tr.World.TrapsKnown[gap].Type != "hatch" || tr.World.TrapsKnown[gap].ActiveAgainTurn != 0 {
		t.Fatal(tr.World.TrapsKnown)
	}
}

func TestMaskedBagDiscoveredOnArrival(t *testing.T) {
	var tr Tracker
	start, landing, unseen := point{4, 5}, point{5, 5}, point{6, 5}
	m := mouse("m", start, 5)
	s := game.Snapshot{RoundID: "bags", TurnNo: 4, Mice: []game.Mouse{m}}
	frame(&tr, s)
	tr.Remember(game.Command{RoundID: s.RoundID, TurnNo: 4, Mice: []game.MouseAction{{ID: m.ID, Path: []point{landing}}}})
	m.Position = landing
	s.TurnNo++
	s.Mice = []game.Mouse{m}
	s.Bags = []game.LootBag{{Position: landing}, {Position: unseen}}
	s.Moves = []game.MoveResult{{MouseID: m.ID, Completed: true, Steps: 1, Position: &landing}}
	frame(&tr, s)
	if tr.World.BagBlocked[m.ID][landing] != m.InventorySig() || tr.World.BagBlocked[m.ID][unseen] != "" {
		t.Fatal(tr.World.BagBlocked)
	}
}
