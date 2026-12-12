package strategy

import (
	"context"
	"datsescape/internal/game"
	"testing"
	"time"
)

func TestV18SoloWindow(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		gain, floor, remaining              int
		gap, unaccepted, extra, exit, macro bool
		want                                bool
	}{
		{name: "loaded", gain: 9, floor: 24, remaining: 80, want: true},
		{name: "ten", gain: 10, remaining: 80},
		{name: "25 floor", floor: 25, remaining: 85},
		{name: "79 left", remaining: 79},
		{name: "gap", remaining: 180, gap: true},
		{name: "missing accepted action", remaining: 180, unaccepted: true},
		{name: "temporary ally", remaining: 180, extra: true},
		{name: "exit", remaining: 180, exit: true},
		{name: "active macro", remaining: 180, macro: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := game.DefaultConfig()
			cfg.EnableMacroNav = false
			cfg.EnableStuckSoloRecall = true
			w := ground(1, 1, m("a", 2, 1, 5))
			w.Estimate = game.Estimate{Valid: true, Center: p{302, 1}, Radius: 305}
			w.Size = &[2]int{605, 3}
			for x := 1; x <= 32; x++ {
				w.SetCell(p{x, 1}, game.Cell{Kind: game.Floor})
			}
			var pl Planner
			for i := 0; i <= 35; i++ {
				w.TurnNo++
				if i == 17 && tc.gap {
					w.TurnNo++
				}
				w.RoundEndAt = w.ObservedAt.Add(time.Duration(tc.remaining) * time.Second)
				w.Mice = w.Mice[:1]
				if i == 17 && tc.extra {
					w.Mice = append(w.Mice, m("b", 3, 1, 2))
				}
				if i == 17 && tc.unaccepted {
					w.LastAccepted = game.Command{}
				}
				if i == 18 {
					for k := 0; k < tc.floor; k++ {
						q := p{k + 40, 1}
						w.SetCell(q, game.Cell{Kind: game.Floor})
						w.MarkNavDirty(q)
					}
				}
				if i == 35 {
					w.Mice[0].Position[0] += tc.gain
					if tc.exit {
						w.Confirmed = []p{{302, 1}}
					}
					if tc.macro {
						w.Size = nil
						pl.routes["a"].endEscape()
						pl.routes["a"].flatUntil = 0
						cfg.EnableMacroNav = true
					}
				}
				d := pl.Decide(context.Background(), w, cfg)
				if d.Recall != (i == 35 && tc.want) {
					t.Fatalf("tick %d recall=%t, goals=%v", i, d.Recall, d.Goals)
				}
				if tc.macro && i == 35 && d.Goals["a"].Mode != "macro courier" {
					t.Fatalf("no active macro: %v", d.Goals)
				}
				w.LastAccepted = d.Command
			}
		})
	}
}

func TestV18SoloThresholdsAndReset(t *testing.T) {
	cfg := game.DefaultConfig()
	cfg.EnableMacroNav = false
	cfg.EnableStuckSoloRecall = true
	for _, radius := range []int{214, 215} {
		w := ground(1, 1, m("a", 0, 0, 4))
		w.Estimate = game.Estimate{Valid: true, Center: p{radius, 0}, Radius: 300}
		w.Size = &[2]int{601, 1}
		w.RoundEndAt = w.ObservedAt.Add(100 * time.Second)
		var pl Planner
		for i := 0; i <= 72; i++ {
			w.TurnNo++
			cfg.EnableStuckSoloRecall = i != 36
			d := pl.Decide(context.Background(), w, cfg)
			if d.Recall != (radius == 215 && (i == 35 || i == 72)) {
				t.Fatalf("r=%d i=%d recall=%v", radius, i, d.Recall)
			}
			w.LastAccepted = d.Command
		}
	}
}
