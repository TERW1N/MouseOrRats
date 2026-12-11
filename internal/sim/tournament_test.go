package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sort"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

func TestTournamentDeterminism(t *testing.T) {
	o := Defaults()
	o.Diameter, o.Turns, o.Teams, o.Rounds, o.Workers = 101, 22, 5, 2, 1
	o.RecordTeam = "our-0"
	base := game.DefaultConfig()
	alt := base
	alt.CarryThreshold = 2
	run := func() (string, []byte) {
		t.Helper()
		var replay bytes.Buffer
		r, err := Run(context.Background(), o, []game.Config{base, alt}, nil, &replay)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b), replay.Bytes()
	}
	r1, b1 := run()
	o.Workers = 2
	r2, b2 := run()
	if r1 != r2 || !bytes.Equal(b1, b2) {
		t.Fatal("same seeds changed standings or recording across worker counts")
	}
	frames := 0
	lastRound := ""
	if err := record.Read(bytes.NewReader(b1), func(e record.Entry) error {
		if e.Kind == "arena" {
			if frames%o.Turns == 0 && lastRound == e.RoundID {
				t.Fatal("round not advanced")
			}
			lastRound = e.RoundID
			if e.TurnNo != frames%o.Turns+1 || !e.TS.Equal(virtualTime(e.TurnNo)) {
				t.Fatal(e.TurnNo, e.TS)
			}
			frames++
		}
		return nil
	}); err != nil || frames != o.Rounds*o.Turns {
		t.Fatal(err, frames)
	}
}
func TestTableOneAndMetrics(t *testing.T) {
	for _, v := range [][2]int{{1, 150}, {2, 114}, {3, 89}, {4, 69}, {5, 58}, {6, 50}, {7, 44}, {8, 43}, {20, 31}, {49, 2}, {50, 0}, {99, 0}} {
		if points(v[0], 5) != v[1] || points(v[0], 0) != 0 {
			t.Fatal(v)
		}
	}
	rows := []Row{{Stats: Stats{Name: "first", Score: 10, Kills: 2, PickedCoins: 4, DeliveredCoins: 3, TripTurns: 12, Trips: 2}}, {Stats: Stats{Name: "zero"}}, {Stats: Stats{Name: "shorter", Score: 10, Kills: 1, Steps: 8}}, {Stats: Stats{Name: "longer", Score: 10, Kills: 1, Steps: 10}}, {Stats: Stats{Name: "more_lost", Score: 10, Kills: 1}}}
	rows[4].Losses.Recall = 1
	rankRows(rows, 50, false)
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"first", "shorter", "longer", "more_lost", "zero"}) || *rows[0].NetPer100 != 20 || *rows[0].DeliveryRatio != .75 || *rows[0].AvgTripTurns != 6 || rows[4].DeliveryRatio != nil || rows[4].AvgTripTurns != nil || rows[4].TournamentPoints != 0 {
		t.Fatal(rows)
	}
}
func TestRivalControllers(t *testing.T) {
	e := field(2)
	e.our = 0
	e.board.distances()
	near := e.board.center.Sub(point{8, 6})
	u := mouse(e, 0, near, game.Right)
	v := mouse(e, 5, near.Add(point{11, 0}), game.Right)
	v.Pocket.Coins = 4
	u.Pocket.Cheese = 1
	r := rival{kind: shark, rng: stream(42, 100)}
	cmd := r.decide(e, 0, &ballForecast{})
	if len(cmd.Mice) != 1 || cmd.Mice[0].Target != v.ID || !cmd.Mice[0].Boost {
		t.Fatal(cmd)
	}
	e.Step([]game.Command{cmd})
	if v.HP != 50 || u.Pocket.Cheese != 0 {
		t.Fatal(u, v)
	}
	t.Run("farmer_heal", func(t *testing.T) {
		r.kind = farmer
		u.HP = 50
		u.Pocket.Cheese = 1
		cmd = r.decide(e, 0, &ballForecast{})
		if len(cmd.Mice) != 1 || cmd.Mice[0].Heal != 1 {
			t.Fatal(cmd)
		}
	})
	t.Run("naive_forecast", func(t *testing.T) {
		b := ball{pos: point{10, 10}, facing: game.Right}
		e.board.balls = []ball{b}
		f := e.forecast()
		if !f.near.has(e.board.index(point{14, 10})) || f.near.has(e.board.index(point{15, 10})) || !f.full.has(e.board.index(point{16, 10})) {
			t.Fatal(f)
		}
	})
}

// The benchmark times the same step as the CLI, including perception, every
// controller and all eight phases. Keep wall-clock metrics out of seeded results.
func BenchmarkRoundTurns(b *testing.B) {
	o := Defaults()
	f := game.ConfigFile{Path: "../../configs/bot.json"}
	if err := f.Reload(); err != nil {
		b.Fatal(err)
	}
	var durations []time.Duration
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		m, err := newMatch(o, []game.Config{f.Value}, nil, -1, nil)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		for range o.Turns {
			start := time.Now()
			if err := m.step(context.Background()); err != nil {
				b.Fatal(err)
			}
			durations = append(durations, time.Since(start))
		}
	}
	b.StopTimer()
	slices.Sort(durations)
	n := len(durations)
	millis := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	b.ReportMetric(millis(durations[(n*95-1)/100]), "ms/p95")
	b.ReportMetric(millis(durations[n-1]), "ms/max")
	cut := sort.Search(n, func(i int) bool { return durations[i] >= 15*time.Millisecond })
	b.ReportMetric(float64(n-cut)/float64(b.N), "turns>=15ms/round")
}
