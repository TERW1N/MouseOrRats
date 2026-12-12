package strategy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/runner"
)

func v18Prefix(t *testing.T, round string, turn int, check func(*game.World, game.Config)) {
	t.Helper()
	files, err := filepath.Glob("../../logs/" + round + "-*.jsonl")
	if err != nil || len(files) == 0 {
		t.Fatalf("missing replay %s: %v", round, err)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg := game.ConfigFile{Path: "../../configs/bot.json"}
	if err := cfg.Reload(); err != nil {
		t.Fatal(err)
	}
	cfg.Value.CombatMode = game.CombatHybrid
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := false
	err = runner.Replay(ctx, f, io.Discard, replayDecision(func(w *game.World, c game.Config) game.TickDecision {
		if w.TurnNo <= turn {
			check(w, c)
		}
		if w.TurnNo == turn {
			seen = true
			cancel()
		}
		return game.TickDecision{}
	}), cfg.Value)
	if !seen || err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(round, turn, err)
	}
}

// V1.7.2 Preset A hybrid, recorded prefix only, including goal selection
// and validation notes. Equal scores alone do not prove identical commands.
func TestV18AllFalseAndRimCombat18572(t *testing.T) {
	var control, fast Planner
	hash := sha256.New()
	count, seen := 0, 0
	v18Prefix(t, "18572", 25, func(w *game.World, c game.Config) {
		dirty := w.DirtyCells
		d := control.Decide(context.Background(), w, c)
		clean, notes := rules.ValidateAndSanitize(w, d)
		if err := json.NewEncoder(hash).Encode([]any{clean.Command, d.Goals, notes}); err != nil {
			t.Fatal(err)
		}
		w.DirtyCells = dirty
		c.EnableFastRimExit = true
		alt := fast.Decide(context.Background(), w, c)
		moved, warnings := rules.ValidateAndSanitize(w, alt)
		if len(warnings) > 0 {
			t.Fatal(w.TurnNo, warnings)
		}
		if w.TurnNo < 9 {
			return
		}
		seen++
		for i, a := range clean.Mice {
			if a.Target != "" {
				count++
			}
			if (moved.Mice[i].Target != "" || a.Target != "") && !reflect.DeepEqual(moved.Mice[i], a) {
				t.Fatalf("T%d lost strike %+v -> %+v", w.TurnNo, a, moved.Mice[i])
			}
		}
	})
	if seen != 17 || count != 10 || fmt.Sprintf("%x", hash.Sum(nil)) != "609bb6ba98cda854442f60bce61edb82a0bdbd7888c5b1c76a9da4ad651f5194" {
		t.Fatalf("legacy drift: frames=%d strikes=%d digest=%x", seen, count, hash.Sum(nil))
	}
}

func TestV18KeepLiveCouriers(t *testing.T) {
	for _, tc := range []struct {
		id       string
		turn     int
		pos, end p
	}{
		{"18545", 323, p{403, 412}, p{409, 412}}, {"18551", 566, p{407, 416}, p{411, 413}},
		{"18560", 162, p{466, 373}, p{469, 370}}, {"18572", 175, p{552, 499}, p{552, 491}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var pl Planner
			v18Prefix(t, tc.id, tc.turn, func(w *game.World, c game.Config) {
				if w.TurnNo < tc.turn-40 {
					return
				}
				c.EnableStuckSoloRecall = true
				d := pl.Decide(context.Background(), w, c)
				if d.Recall {
					t.Fatalf("lost courier T%d", w.TurnNo)
				}
				if w.TurnNo != tc.turn {
					return
				}
				clean, notes := rules.ValidateAndSanitize(w, d)
				if len(notes) > 0 {
					t.Fatal(notes)
				}
				for i, m := range w.Mice {
					if m.Position != tc.pos {
						continue
					}
					if m.Pocket.Coins == 0 || radial(m.Position, pl.nav.center) >= 215 || clean.Mice[i].Landing(m.Position) != tc.end {
						t.Fatal("changed delivery/breakthrough", m, d.Goals, clean.Mice[i])
					}
					return
				}
				t.Fatal("missing courier")
			})
		})
	}
}

func TestV18BallSafetyOnlyChangesTrailCost(t *testing.T) {
	w := ground(8, 3, m("a", 1, 1, 4))
	q := p{2, 1}
	w.BallTrapFree = map[p]bool{q: true}
	if trailEntry(w, q, game.Floor, 14) != 0 || w.OwnSafe[q] {
		t.Fatal("lane treated as a walked trail")
	}
	w.BallDangerHard[q] = 1
	d := dispatch{w: w}
	j := job{mouse: w.Mice[0]}
	if d.safePath(&j, []p{q}) {
		t.Fatal("walked into the ball")
	}
	delete(w.BallDangerHard, q)
	w.BallDangerSoft = map[p]bool{q: true}
	j.mouse.HP = 75
	if d.safePath(&j, []p{q}) {
		t.Fatal("walked into a soft sweep")
	}
	if math.Abs(trailEntry(w, p{2, 2}, game.Floor, 14)-14) > 0 {
		t.Fatal("unrelated floor")
	}
}
