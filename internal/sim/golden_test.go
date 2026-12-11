package sim

import (
	"encoding/json"
	"errors"

	"io"
	"os"
	"path/filepath"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

// Only observations available before the command are admitted to the board.
// The following arena's roster is used exclusively as the position/HP oracle.
func replayGolden(t *testing.T, frames []game.Snapshot, cmds []game.Command) {
	t.Helper()
	a := newArena(911)
	e := newEngine(a, 42, 1000, []string{"our-0"}, 1, DefaultRules())
	first := frames[0]
	e.roundID, e.turn = first.RoundID, first.TurnNo
	for i, m := range first.Mice {
		u := mouse(e, i, m.Position, m.Facing)
		delete(e.ids, u.ID)
		u.Mouse = m
		e.ids[m.ID] = i
	}
	e.teams[0].start = e.turn
	for j, cmd := range cmds {
		s := frames[j]
		for _, p := range s.Cells {
			a.carve(p)
		}
		for _, p := range s.Walls {
			if a.inSquare(p) {
				a.floor[a.index(p)] = false
			}
		}
		for _, m := range s.Mice {
			a.carve(m.Position)
		}
		a.balls = nil
		for _, v := range s.Traps {
			if v.Type == "ball" && v.Active {
				a.balls = append(a.balls, ball{pos: v.Position, facing: v.Facing})
			}
		}
		e.Step([]game.Command{cmd})
		want := frames[j+1]
		alive := 0
		for _, u := range e.units {
			if u.live {
				alive++
			}
		}
		if alive != len(want.Mice) {
			t.Fatalf("turn %d: %d survivors, server %d", want.TurnNo, alive, len(want.Mice))
		}
		for _, m := range want.Mice {
			i, ok := e.ids[m.ID]
			u := e.units[i]
			if !ok || !u.live || u.Position != m.Position || u.HP != m.HP {
				t.Fatalf("turn %d mouse %s: got %v HP %d, server %v HP %d", want.TurnNo, m.ID, u.Position, u.HP, m.Position, m.HP)
			}
		}
	}
}

func TestGoldenServerTurns(t *testing.T) {
	files, err := filepath.Glob("../../logs/[0-9]*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		sampleGolden(t)
		return
	}
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		var frames []game.Snapshot
		var cmds []game.Command
		var queued *game.Command
		err = record.Read(f, func(v record.Entry) error {
			if !v.OK() {
				return nil
			}
			switch v.Kind {
			case "arena":
				var s game.Snapshot
				if err := json.Unmarshal(v.RawResp, &s); err != nil {
					return err
				}
				if len(frames) > 0 {
					last := frames[len(frames)-1]
					if s.TurnNo == last.TurnNo && s.RoundID == last.RoundID {
						return nil
					}
					if queued == nil || s.RoundID != last.RoundID || s.TurnNo != last.TurnNo+1 {
						frames = nil
						cmds = nil
					} else {
						cmds = append(cmds, *queued)
					}
				}
				queued = nil
				if len(s.Mice) == 0 && len(frames) == 0 {
					return nil
				}
				frames = append(frames, s)
				if len(frames) == 3 {
					return io.EOF
				}
			case "move":
				var cmd game.Command
				if err := json.Unmarshal(v.RawReq, &cmd); err != nil {
					return err
				}
				if n := len(frames); n > 0 && cmd.RoundID == frames[n-1].RoundID && cmd.TurnNo == frames[n-1].TurnNo {
					queued = &cmd
				}
			}
			return nil
		})
		if closeErr := f.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		if len(frames) == 3 {
			t.Logf("%s: arena %d → %d → %d, %d mice", filepath.Base(name), frames[0].TurnNo, frames[1].TurnNo, frames[2].TurnNo, len(frames[0].Mice))
			replayGolden(t, frames, cmds)
			return
		}
	}
	t.Fatal("recordings present, no three consecutive arenas with accepted commands")
}

func sampleGolden(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	var s game.Snapshot
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	// Fixed independent oracle for the north-facing sample spawn.
	const id = "e9e682e2-f9c5-4bd7-956f-e6c6f5c6a3cd"
	next := s
	next.TurnNo++
	next.Mice = append([]game.Mouse(nil), s.Mice...)
	found := false
	for i, m := range next.Mice {
		if m.ID == id {
			found = true
			next.Mice[i].Position = point{529, 889}
		}
	}
	if !found {
		t.Fatalf("sample fixture mouse %s missing", id)
	}
	cmd := game.Command{RoundID: s.RoundID, TurnNo: s.TurnNo, Mice: []game.MouseAction{{ID: id, Path: []point{{529, 890}, {529, 889}}}}}
	replayGolden(t, []game.Snapshot{s, next}, []game.Command{cmd})
}

func TestGoldenSampleFixture(t *testing.T) { sampleGolden(t) }
