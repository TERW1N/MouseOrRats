package world

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
)

func spawnLine(when time.Time, msg string) api.LogMessage {
	return api.LogMessage{Time: when.Format(time.RFC3339Nano), Message: msg}
}

func Test18528RespawnServerClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		gap  bool
	}{{"empty frames", false}, {"missed empty frames", true}} {
		t.Run(tc.name, func(t *testing.T) {
			const rtt = 18 * time.Millisecond
			now := func(turn int) time.Time { return at.Add(time.Duration(turn) * 1500 * time.Millisecond) }
			var tr Tracker
			s := game.Snapshot{RoundID: "18528", Size: &[2]int{823, 823}, TurnNo: 1,
				Mice: []game.Mouse{mouse("a", point{782, 266}, 0), mouse("b", point{783, 266}, 0)}}
			update := func(turn int) {
				s.TurnNo = turn
				tr.UpdateTimed(s, now(turn), time.Time{}, game.DefaultConfig(), rtt)
			}
			update(1)
			group := tr.World.MouseSpawnGroup["a"]
			for i := range s.Mice {
				s.Mice[i].ImmunityTurns = 4
			}
			update(339)
			if !tc.gap {
				s.Mice = nil
				for turn := 340; turn < 345; turn++ {
					update(turn)
				}
			}
			birth := now(345).Add(-rtt - 97*time.Millisecond)
			born := spawnLine(birth, "no mice left in the maze — respawned 2 in respawn room 136")
			old := spawnLine(birth.Add(-time.Millisecond), "mouse a cannot enter respawn room 382 from the maze")
			s.Mice = []game.Mouse{mouse("a", point{197, 747}, 0), mouse("b", point{198, 747}, 0)}
			update(345)
			if tc.gap && tr.World.MouseSpawn["a"] != game.SpawnOutside {
				t.Fatal("reset a reused ID on displacement alone")
			}
			tr.ApplyLogs([]api.LogMessage{old})
			if !tc.gap && tr.World.MouseSpawn["a"] != game.SpawnInside {
				t.Fatal("ambiguous old block reopened the previous trip")
			}
			s.Mice[1].ImmunityTurns = 4
			update(346)
			// The rolling log arrives after the second mouse has already left.
			update(347)
			tr.ApplyLogs([]api.LogMessage{old, born})
			tr.ApplyLogs([]api.LogMessage{born})
			w := &tr.World
			if !tr.tripStartAt.Equal(birth) || tr.tripStartTurn != 345 || w.Expedition.Number != 2 ||
				w.Expedition.StartTurn != 345 || w.Expedition.StartMice != 2 || w.Expedition.Completed != 1 {
				t.Fatalf("birth %v, expedition %+v", tr.tripStartAt, w.Expedition)
			}
			if w.MouseSpawn["a"] != game.SpawnInside || w.MouseSpawn["b"] != game.SpawnOutside ||
				w.MouseSpawnStart["a"] != (point{197, 747}) || w.MouseSpawnGroup["a"] == group ||
				w.MouseSpawnGroup["a"] == 0 || w.MouseSpawnGroup["a"] != w.MouseSpawnGroup["b"] {
				t.Fatal(w.MouseSpawn, w.MouseSpawnStart, w.MouseSpawnGroup)
			}
			// An unbounded event in the RTT window is safe only with the birth timestamp.
			block := "mouse a cannot enter respawn room 136 from the maze"
			tr.ApplyLogs([]api.LogMessage{spawnLine(birth.Add(-time.Microsecond), block)})
			if w.MouseSpawn["a"] != game.SpawnInside {
				t.Fatal("older than the server birth")
			}
			tr.ApplyLogs([]api.LogMessage{spawnLine(now(347).Add(-time.Millisecond), block)})
			if w.MouseSpawn["a"] != game.SpawnOutside {
				t.Fatal("ignored a definite current-trip block")
			}
			s.RoundID = "next"
			update(1)
			if !tr.tripStartAt.IsZero() || tr.tripStartTurn != 1 || w.Expedition.Number != 1 {
				t.Fatal("birth survived round change", tr.tripStartAt, w.Expedition)
			}
		})
	}
}

func Test18528RimGapAndIndividualReturn(t *testing.T) {
	var tr Tracker
	a, b := mouse("f94d84", point{782, 265}, 0), mouse("returning", point{783, 265}, 0)
	s := game.Snapshot{RoundID: "18528", TurnNo: 1, Size: &[2]int{823, 823}, Mice: []game.Mouse{a, b}}
	frame(&tr, s)
	oldGroup := tr.World.MouseSpawnGroup[a.ID]
	s.TurnNo = 4
	a.Position, a.ImmunityTurns, b.ImmunityTurns = point{779, 266}, 4, 4
	s.Mice = []game.Mouse{a, b}
	frame(&tr, s)
	s.TurnNo = 10
	a.Position, a.ImmunityTurns = point{785, 288}, 0
	s.Mice = []game.Mouse{a}
	frame(&tr, s)
	s.TurnNo++
	b.Position, b.ImmunityTurns = point{198, 747}, 0
	s.Mice = []game.Mouse{a, b}
	frame(&tr, s)
	s.TurnNo++
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(10500*time.Millisecond), "mouse returning cannot enter respawn room 1")})
	w := &tr.World
	if w.MouseSpawn[a.ID] != game.SpawnOutside || w.MouseSpawnGroup[a.ID] != oldGroup ||
		w.MouseSpawn[b.ID] != game.SpawnInside || w.MouseSpawnGroup[b.ID] == oldGroup || w.MouseSpawnStart[b.ID] != b.Position ||
		w.Expedition.Number != 1 || w.Expedition.StartTurn != 1 {
		t.Fatal(w.MouseSpawn, w.MouseSpawnGroup, w.Expedition)
	}
}

func TestBlockInGapWaitsForNewServerBirth(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", Size: &[2]int{823, 823}, TurnNo: 1, Mice: []game.Mouse{mouse("a", point{782, 265}, 0)}}
	frame(&tr, s)
	s.TurnNo++
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(1500*time.Millisecond), "respawned 1 in respawn room 1")})
	s.TurnNo = 10
	s.Mice[0].Position = point{198, 747}
	frame(&tr, s)
	// This line arrives in a separate response, before the birth that dates
	// it. The old expedition's server timestamp alone cannot disambiguate it.
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(9900*time.Millisecond), "mouse a cannot enter respawn room 2")})
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(9800*time.Millisecond), "respawned 1 in respawn room 2")})
	if tr.World.Expedition.Number != 2 || tr.World.MouseSpawn["a"] != game.SpawnOutside || tr.World.MouseSpawnStart["a"] != s.Mice[0].Position {
		t.Fatal("lost the blocked-door report after the birth was established", tr.World.MouseSpawn, tr.World.Expedition)
	}
}

func TestLateBirthKeepsNewTripOutcomes(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", Size: &[2]int{823, 823}, TurnNo: 1}
	for _, id := range []string{"a", "b", "c", "d"} {
		s.Mice = append(s.Mice, mouse(id, point{782, 265}, 0))
	}
	frame(&tr, s)
	s.TurnNo = 10
	for i := range s.Mice {
		s.Mice[i].Position = point{197 + i, 747}
	}
	frame(&tr, s)
	s.TurnNo++
	s.Mice[2].Pocket.Coins = 3
	frame(&tr, s)
	s.TurnNo++
	s.Mice = s.Mice[:1]
	s.Moves = []game.MoveResult{{MouseID: "b", Reason: "dead"}}
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(12*time.Second), "mouse c evacuated")})
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(9900*time.Millisecond), "respawned 4 in respawn room 136")})
	e := &tr.World.Expedition
	if e.Number != 2 || e.StartTurn != 10 || e.StartMice != 4 || e.Losses != 1 ||
		e.Evacuated != 1 || e.DeliveredCoins != 3 || e.Score != 46 || e.PendingDisappearances != 1 {
		t.Fatal("wrong trip after delayed birth", *e)
	}
	tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(11500*time.Millisecond), "mouse d died at [198 746]")})
	if e.Losses != 2 || e.PendingDisappearances != 0 || tr.CoinsDelivered != 3 {
		t.Fatal("late outcome credited to the wrong cohort", *e)
	}
}

func TestSpawnDamageUsesEventPositionAndPreservesExit(t *testing.T) {
	for _, msg := range []string{"took 10 spawn damage for overstaying (HP 90)", "took spawn damage 10 (HP 90/100)"} {
		var tr Tracker
		hit := point{197, 747}
		s := game.Snapshot{RoundID: "18528", Size: &[2]int{823, 823}, TurnNo: 355}
		for _, id := range []string{"inside", "immune", "distant", "returned", "gone"} {
			m := mouse(id, hit, 0)
			m.HP = 90 // On restart this is weak evidence of being outside.
			s.Mice = append(s.Mice, m)
		}
		frame(&tr, s)
		s.TurnNo++
		s.Mice = s.Mice[:4]
		s.Mice[0].Position = point{198, 747}
		s.Mice[1].ImmunityTurns, s.Mice[3].ImmunityTurns = 4, 1
		s.Mice[2].Position = point{212, 747}
		frame(&tr, s)
		s.Mice[3].ImmunityTurns = 0
		s.TurnNo++
		frame(&tr, s)
		for _, id := range []string{"inside", "immune", "distant", "returned", "gone"} {
			tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(355500*time.Millisecond), "mouse "+id+" "+msg)})
			want := game.SpawnOutside
			if id == "inside" {
				want = game.SpawnInside
			}
			if tr.World.MouseSpawn[id] != want {
				t.Errorf("%s %s: state %v, want %v", id, msg, tr.World.MouseSpawn[id], want)
			}
		}
		if tr.World.Grid[hit].Kind != game.Spawn || tr.World.Grid[s.Mice[0].Position].Kind != game.Floor {
			t.Fatal("used receipt position instead of event position")
		}
	}
}

func Test18528RecordedBirthAfterMissedEmptyArenas(t *testing.T) {
	f, err := os.Open("../../logs/18528-fa04ec_20261211T225257.297411000Z.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tr Tracker
	var offset time.Duration
	var earliest time.Time
	err = record.Read(f, func(e record.Entry) error {
		if e.TurnNo > 356 {
			return io.EOF
		}
		if !e.OK() || e.TurnNo >= 340 && e.TurnNo < 345 {
			return nil // Drop all evidence from the five empty turns.
		}
		rtt := time.Duration(e.LatencyMs * float64(time.Millisecond))
		received := e.TS.Add(rtt)
		switch e.Kind {
		case "rounds":
			var rounds api.RoundsResp
			if err := json.Unmarshal(e.RawResp, &rounds); err != nil {
				return err
			}
			offset = rounds.Now.Sub(received)
		case "arena":
			var s game.Snapshot
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return err
			}
			tr.UpdateTimed(s, received.Add(offset), time.Time{}, game.DefaultConfig(), rtt)
			if s.TurnNo == 345 {
				earliest = tr.World.ObservedAt.Add(-rtt)
			}
		case "move":
			var cmd game.Command
			if err := json.Unmarshal(e.RawReq, &cmd); err != nil {
				return err
			}
			tr.Remember(cmd)
		case "logs":
			var logs []api.LogMessage
			if err := json.Unmarshal(e.RawResp, &logs); err != nil {
				return err
			}
			tr.ApplyLogs(logs)
		}
		return nil
	})
	if !errors.Is(err, io.EOF) {
		t.Fatalf("recording did not pass T356: %v", err)
	}
	const born = "2026-12-11T22:53:38.409745265Z"
	w := &tr.World
	if tr.tripStartAt.Format(time.RFC3339Nano) != born || earliest.Sub(tr.tripStartAt).Round(time.Millisecond) != 97*time.Millisecond ||
		w.Expedition.Number != 2 || w.Expedition.StartTurn != 345 || len(w.Mice) != 5 {
		t.Fatal(tr.tripStartAt, earliest, w.Expedition)
	}
	for _, m := range w.Mice {
		want := game.SpawnOutside
		if m.HP == 90 { // The two mice still in room 136 in the recorded run.
			want = game.SpawnInside
		}
		if w.MouseSpawn[m.ID] != want {
			t.Fatalf("T356 %s at %v: state %v, want %v", m.ID, m.Position, w.MouseSpawn[m.ID], want)
		}
	}
}
