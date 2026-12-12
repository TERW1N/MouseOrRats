package world

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func TestMixedRollingLogAfterT127Restart(t *testing.T) {
	var tr Tracker
	cfg := game.DefaultConfig()
	// Local receipt plus the /rounds offset. Keep the last 12 ms of each
	// request ambiguous, as the server may already have taken its snapshot.
	local := at.Add(-3 * time.Hour)
	offset := 3*time.Hour + 105*time.Millisecond
	server := func(turn int) time.Time { return local.Add(time.Duration(turn-127)*1500*time.Millisecond + offset) }
	for turn := 127; turn <= 130; turn++ {
		tr.UpdateTimed(game.Snapshot{RoundID: "18520-f50846", TurnNo: turn}, server(turn), time.Time{}, cfg, 12*time.Millisecond)
	}
	fresh, old, ambiguous := point{92, 425}, point{44, 420}, point{47, 439}
	log := func(when time.Time, msg string) api.LogMessage {
		return api.LogMessage{Time: when.Format(time.RFC3339Nano), Message: msg}
	}
	batch := []api.LogMessage{
		log(server(130).Add(-100*time.Millisecond), "mouse a teleported [92 425] -> [95 429]"),
		log(server(110), "mouse b fell into a hatch at [44 420]"),
		log(server(129).Add(-time.Millisecond), "mouse c fell into a hatch at [47 439]"),
		log(server(100), "mouse a teleported [92 425] -> [65 407]"),
	}
	tr.ApplyLogs(batch)
	tr.ApplyLogs(batch)
	for q, want := range map[point]int{fresh: 134, old: 0, ambiguous: 0} {
		if v, ok := tr.World.TrapsKnown[q]; !ok || v.ActiveAgainTurn != want {
			t.Fatal(q, v, want)
		}
	}
	tr.UpdateTimed(game.Snapshot{RoundID: "18520-f50846", TurnNo: 133}, server(133), time.Time{}, cfg, 12*time.Millisecond)
	tr.ApplyLogs([]api.LogMessage{log(server(132), "hatch fired at [3 4]")})
	if v, ok := tr.World.TrapsKnown[point{3, 4}]; !ok || v.ActiveAgainTurn != 0 {
		t.Fatal("gap", v)
	}
}

func TestSpawnEvidenceAndAcceptedBlockedStep(t *testing.T) {
	var tr Tracker
	rim, inside := point{5, 80}, point{75, 80}
	s := game.Snapshot{RoundID: "r", Size: &[2]int{161, 161}, TurnNo: 127, Mice: []game.Mouse{mouse("a", rim, 0)}}
	s.Mice[0].HP = 25
	frame(&tr, s)
	if tr.World.Grid[rim].Kind != game.Floor {
		t.Fatal("restart created a room")
	}
	path := []point{{6, 80}, {7, 80}, {8, 80}}
	tr.Remember(game.Command{RoundID: "r", TurnNo: 127, Mice: []game.MouseAction{{ID: "a", Path: path}}})
	s.TurnNo++
	s.Mice[0].Position = path[1]
	s.Moves = []game.MoveResult{{MouseID: "a", Steps: 2, Requested: 3, Position: &path[1]}}
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(128 * time.Second).Format(time.RFC3339Nano), Message: "mouse a move truncated at [7 80]: cannot enter respawn room 1 from the maze (2/3 steps)"}})
	if tr.World.Grid[path[1]].Kind != game.Floor || tr.World.Grid[path[2]].Kind != game.Spawn {
		t.Fatal(tr.Spawns)
	}
	s.TurnNo++
	s.Moves = nil
	s.Mice = nil
	frame(&tr, s)
	s.TurnNo++
	for i := 0; i < 4; i++ {
		s.Mice = append(s.Mice, mouse(fmt.Sprint(i), point{5, 78 + i}, 0))
	}
	s.Mice = append(s.Mice, mouse("already left", inside, 1))
	frame(&tr, s)
	for _, m := range s.Mice[:4] {
		if tr.World.Grid[m.Position].Kind != game.Spawn {
			t.Fatal("0 to k", m)
		}
	}
	if tr.World.Grid[inside].Kind == game.Spawn {
		t.Fatal("interior marked")
	}
	s.TurnNo++
	s.Mice = []game.Mouse{mouse("new", point{6, 72}, 0), mouse("wounded", point{6, 73}, 0)}
	s.Mice[1].HP = 99
	frame(&tr, s)
	if tr.World.Grid[s.Mice[0].Position].Kind != game.Spawn || tr.World.Grid[s.Mice[1].Position].Kind != game.Floor {
		t.Fatal("new cohort", tr.Spawns)
	}
}

func TestRespawnAndDamageLogsAreTiedToTheirArena(t *testing.T) {
	var tr Tracker
	a, b := point{1, 78}, point{8, 89}
	s := game.Snapshot{RoundID: "r", Size: &[2]int{161, 161}, TurnNo: 127, Mice: []game.Mouse{mouse("a", a, 0), mouse("b", b, 1)}}
	frame(&tr, s)
	clock := at.Add(128 * time.Second).Format(time.RFC3339Nano)
	tr.ApplyLogs([]api.LogMessage{{Time: clock, Message: "no mice left in the maze — respawned 4 in respawn room 279"}, {Time: clock, Message: "mouse b took spawn damage 10 (HP 90/100)"}})
	s.TurnNo++
	s.Mice[1].Position = point{9, 89}
	frame(&tr, s)
	if tr.World.Grid[a].Kind != game.Spawn || tr.World.Grid[b].Kind != game.Spawn || tr.World.Grid[s.Mice[1].Position].Kind != game.Floor {
		t.Fatal(tr.Spawns)
	}
}

func TestEvacuationBeforePendingAndAfterTeleport(t *testing.T) {
	for _, early := range []bool{true, false} {
		for _, coordinate := range []bool{true, false} {
			var tr Tracker
			s := game.Snapshot{RoundID: "r", TurnNo: 127, Mice: []game.Mouse{mouse("a", point{11, 9}, 5)}}
			frame(&tr, s)
			msg := "mouse a evacuated"
			if coordinate {
				msg += " at [11 10]"
			}
			logs := []api.LogMessage{{Time: at.Add(127500 * time.Millisecond).Format(time.RFC3339Nano), Message: msg}}
			if early {
				tr.ApplyLogs(logs)
				tr.ApplyLogs(logs)
			}
			s.TurnNo++
			s.Mice = nil
			s.Moves = []game.MoveResult{{MouseID: "a", Reason: "teleport"}}
			frame(&tr, s)
			tr.ApplyLogs(logs)
			tr.ApplyLogs(logs)
			if e := tr.World.Expedition; tr.CoinsDelivered != 5 || e.Evacuated != 1 || e.DeliveredCoins != 5 || e.Score != 76 || e.PendingDisappearances != 0 {
				t.Fatal(early, coordinate, e)
			}
			if slices.Contains(tr.World.Confirmed, point{11, 10}) != coordinate {
				t.Fatal(tr.World.Confirmed)
			}
		}
	}
}

func TestEnemySafeUsesOnlyWalkedTail(t *testing.T) {
	for _, distance := range []int{5, 7} {
		var tr Tracker
		e := game.EnemyMouse{Mouse: mouse("e", point{10, 10}, 0)}
		s := game.Snapshot{RoundID: "r", TurnNo: 10, Enemy: []game.EnemyMouse{e}}
		frame(&tr, s)
		s.TurnNo++
		s.Enemy[0].Position = point{10 + distance, 10}
		end := 10 + distance
		// The tail can end at the mouse or one step short.
		if distance == 7 {
			end--
		}
		s.Enemy[0].Walked = corridor(end-3, end, 10)
		frame(&tr, s)
		if len(tr.World.EnemySafe) != 4 || tr.World.EnemySafe[point{11, 10}] {
			t.Fatal(tr.World.EnemySafe)
		}
		s.TurnNo++
		s.Enemy[0].Position = point{25, 10}
		s.Enemy[0].Walked = []point{{20, 10}, {25, 10}}
		frame(&tr, s)
		s.TurnNo++
		s.Enemy[0].Walked = corridor(22, 25, 10)
		s.Enemy[0].HP--
		frame(&tr, s)
		s.TurnNo += 3
		s.Enemy[0].HP--
		s.Enemy[0].Position = point{30, 10}
		s.Enemy[0].Walked = corridor(27, 30, 10)
		frame(&tr, s)
		if len(tr.World.EnemySafe) != 4 {
			t.Fatal("gap or HP drop", tr.World.EnemySafe)
		}
	}
}

func TestSameTurnEvacuationBeforeArenaReceipt(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", TurnNo: 128, Mice: []game.Mouse{mouse("a", point{10, 11}, 5)}}
	frame(&tr, s)
	s.TurnNo++
	frame(&tr, s)
	msg := []api.LogMessage{{Time: at.Add(128950 * time.Millisecond).Format(time.RFC3339Nano), Message: "mouse a evacuated"}}
	tr.ApplyLogs(msg)
	s.TurnNo++
	s.Mice = nil
	frame(&tr, s)
	tr.ApplyLogs(msg)
	if tr.CoinsDelivered != 5 || tr.World.Expedition.Evacuated != 1 || tr.PendingDisappearances() != 0 || len(tr.World.Confirmed) != 0 {
		t.Fatal(tr.World.Expedition, tr.World.Confirmed)
	}
}
