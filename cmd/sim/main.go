package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/sim"
)

func value(p *float64) string {
	if p == nil {
		return "null"
	}
	return strconv.FormatFloat(*p, 'f', 3, 64)
}
func table(out io.Writer, rows []sim.Row, hard, finals bool) error {
	w := tabwriter.NewWriter(out, 0, 1, 2, ' ', 0)
	fmt.Fprint(w, "Rank	Team	Score	TP	Net/100	Delivery	AvgTrip	Kills	Loss(H/B/E/S/R)	Invalid	Evacs	WallStops	DeliveredCoins")
	if hard {
		fmt.Fprint(w, "	FirstExitTurn	MinDist	Explored	EnemyLosses(0-1/2+)")
	}
	if finals {
		fmt.Fprint(w, "\tEnemyDeaths(Edge/Middle/Center)\tGrossCoinDrops(Ball/Hatch/Enemy)")
	}
	if len(rows) > 0 && rows[0].Triggers != nil {
		fmt.Fprint(w, "\tSteps\tTriggers(H/T/B)")
	}
	fmt.Fprintln(w)
	for _, r := range rows {
		l := r.Losses
		fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%s\t%s\t%d\t%d/%d/%d/%d/%d\t%d\t%d\t%d\t%d", r.Rank, r.Name, r.Score, r.TournamentPoints, value(r.NetPer100), value(r.DeliveryRatio), value(r.AvgTripTurns), r.Kills, l.Hatch, l.Ball, l.Enemy, l.Spawn, l.Recall, r.Invalid, r.Evacuated, r.WallStops, r.DeliveredCoins)
		if hard {
			exit, dist, explored := "-", "-", "-"
			if strings.HasPrefix(r.Name, "our-") {
				explored = strconv.Itoa(r.Explored)
				if r.FirstExitTurn > 0 {
					exit = strconv.Itoa(r.FirstExitTurn)
				}
			}
			if r.MinDist >= 0 {
				dist = strconv.FormatFloat(r.MinDist, 'f', 2, 64)
			}
			fmt.Fprintf(w, "\t%s\t%s\t%s\t%d/%d", exit, dist, explored, r.EnemyLossesLow, r.EnemyLossesHigh)
		}
		if finals {
			f := sim.FinalsMetrics{}
			if r.Finals != nil {
				f = *r.Finals
			}
			fmt.Fprintf(w, "\t%d/%d/%d\t%d/%d/%d", f.EnemyDeathsEdge, f.EnemyDeathsMiddle, f.EnemyDeathsCenter, f.GrossCoinsDroppedBall, f.GrossCoinsDroppedHatch, f.GrossCoinsDroppedEnemy)
		}
		if h := r.Triggers; h != nil {
			fmt.Fprintf(w, "\t%d\t%d/%d/%d", r.Steps, h.Hatch, h.Teleport, h.Ball)
		}
		fmt.Fprintln(w)
	}
	return w.Flush()
}
func timing(out io.Writer, times []time.Duration) error {
	if len(times) == 0 {
		return nil
	}
	slices.Sort(times)
	ms := func(v time.Duration) float64 { return float64(v) / float64(time.Millisecond) }
	n := len(times)
	_, err := fmt.Fprintf(out, "Turn timing (%d turns): p95 %.3f ms, max %.3f ms\n", n, ms(times[n-1-n/20]), ms(times[n-1]))
	return err
}
func run(ctx context.Context, args []string, out, stderr io.Writer) error {
	o := sim.Defaults()
	fs := flag.NewFlagSet("sim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.Profile, "profile", o.Profile, "map and rules profile: default, live, live-hard, live-finals, live-finals-7x7, live-finals-7x7-s8 or live-finals-real")
	fs.IntVar(&o.FinalsMirrors, "mirror", 0, "number of opposing clones of our-0 (finals profiles only)")
	fs.IntVar(&o.Rules.SpawnImmunity, "spawn-immunity", 0, "first visible immunity after leaving spawn: 7 (default) or 8; seven-mouse profiles only")
	fs.StringVar(&o.Strategy, "strategy", o.Strategy, "our-0 stack: v11 or v12")
	fs.BoolVar(&o.MeasureTurns, "timing", true, "measure elapsed time of each complete simulator turn")
	fs.IntVar(&o.Diameter, "diameter", o.Diameter, "odd board diameter")
	fs.IntVar(&o.Turns, "turns", o.Turns, "turns in a round")
	fs.IntVar(&o.Teams, "teams", o.Teams, "participants including our bots")
	fs.IntVar(&o.Rounds, "rounds", o.Rounds, "number of seeds")
	fs.IntVar(&o.Workers, "workers", o.Workers, "concurrent rounds")
	fs.Int64Var(&o.Seed, "seed", o.Seed, "first round seed")
	mapPath := fs.String("map-jsonl", "", "overlay arena observations from a recording")
	mapTurn := fs.Int("map-turn", -1, "start from observations through the first arena frame at this exact recorded turn")
	mapRound := fs.String("map-round", "", "exact round ID for -map-turn (default: first recorded round)")
	configPaths := fs.String("configs", "configs/bot.json", "one or two comma-separated bot configurations")
	fs.StringVar(configPaths, "config", *configPaths, "single bot configuration")
	fs.StringVar(&o.RecordTeam, "record-team", "", "participant to export, e.g. our-0")
	recordPath := fs.String("record-out", "/tmp/sim.jsonl", "JSONL export path")
	fs.BoolVar(&o.Rules.BallHitsStationary, "ball-hits-stationary", o.Rules.BallHitsStationary, "include stationary mice in ball intersections")
	fs.IntVar(&o.Rules.BallDisarmTurns, "ball-disarm-turns", o.Rules.BallDisarmTurns, "full inactive turns after a ball hits")
	fs.BoolVar(&o.Rules.OmitStaticTrapEvents, "omit-static-trap-events", o.Rules.OmitStaticTrapEvents, "report stationary traps only in team logs and move results")
	fs.BoolVar(&o.Rules.PartialBagPickup, "partial-bag-pickup", o.Rules.PartialBagPickup, "take the contents of a bag that fit")
	fs.BoolVar(&o.Rules.DashHitsDashedTarget, "dash-hits-dashed-target", o.Rules.DashHitsDashedTarget, "hit a target that dashed away from the declared strike cell")
	d := &o.Densities
	fs.Float64Var(&d.Hatch, "hatch-density", d.Hatch, "hatches per eligible cell")
	fs.Float64Var(&d.Teleport, "teleport-density", d.Teleport, "teleports per eligible cell")
	fs.Float64Var(&d.Ball, "ball-density", d.Ball, "balls per eligible cell")
	fs.Float64Var(&d.Coin, "coin-density", d.Coin, "base coin probability per eligible cell (live-finals scales the periphery)")
	fs.Float64Var(&d.Cheese, "cheese-density", d.Cheese, "base cheese probability per eligible cell (live-finals scales the periphery)")
	fs.Float64Var(&d.Gear, "gear-density", d.Gear, "equipment bags per cell")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	preset := sim.ProfileDefaults(o.Profile)
	o.Rules.BaseSpeed, o.Rules.BaseDash = preset.Rules.BaseSpeed, preset.Rules.BaseDash
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["diameter"] {
		o.Diameter = preset.Diameter
	}
	if !explicit["workers"] {
		o.Workers = preset.Workers
	}
	if !explicit["turns"] {
		o.Turns = preset.Turns
	}
	if !explicit["teams"] {
		o.Teams = preset.Teams
	}
	if !explicit["rounds"] {
		o.Rounds = preset.Rounds
	}
	if explicit["map-turn"] && (*mapTurn < 0 || *mapPath == "") {
		return fmt.Errorf("-map-turn requires a nonnegative turn and -map-jsonl")
	}
	if *mapRound != "" && !explicit["map-turn"] {
		return fmt.Errorf("-map-round requires -map-turn")
	}

	if explicit["spawn-immunity"] {
		if !sim.IsSquad7(o.Profile) || (o.Rules.SpawnImmunity != 7 && o.Rules.SpawnImmunity != 8) {
			return fmt.Errorf("-spawn-immunity requires a seven-mouse profile and value 7 or 8")
		}
	} else {
		o.Rules.SpawnImmunity = preset.Rules.SpawnImmunity
	}
	finals := sim.IsFinals(o.Profile)
	hard := o.Profile == "live-hard" || finals
	if explicit["mirror"] && !finals {
		return fmt.Errorf("-mirror requires a finals profile")
	}
	if hard && *mapPath != "" && !explicit["map-turn"] {
		return fmt.Errorf("%s requires -map-turn when using -map-jsonl to avoid future observations", o.Profile)
	}
	if !explicit["ball-disarm-turns"] {
		o.Rules.BallDisarmTurns = preset.Rules.BallDisarmTurns
	}
	if !explicit["cheese-density"] {
		d.Cheese = preset.Densities.Cheese
	}
	if !explicit["coin-density"] {
		d.Coin = preset.Densities.Coin
	}
	if !explicit["hatch-density"] {
		d.Hatch = preset.Densities.Hatch
	}
	if !explicit["teleport-density"] {
		d.Teleport = preset.Densities.Teleport
	}
	if !explicit["ball-density"] {
		d.Ball = preset.Densities.Ball
	}
	if !explicit["gear-density"] {
		d.Gear = preset.Densities.Gear
	}
	paths := strings.Split(*configPaths, ",")
	if len(paths) > 2 {
		return fmt.Errorf("expected one or two configs")
	}
	var configs []game.Config
	for _, path := range paths {
		c := game.ConfigFile{Path: strings.TrimSpace(path)}
		if err := c.Reload(); err != nil {
			return fmt.Errorf("config %s: %w", c.Path, err)
		}
		configs = append(configs, c.Value)
	}
	var overlay *sim.Overlay
	if *mapPath != "" {
		f, err := os.Open(*mapPath)
		if err != nil {
			return err
		}
		if explicit["map-turn"] {
			overlay, err = sim.ReadAnchorOverlay(f, *mapRound, *mapTurn)
		} else {
			overlay, err = sim.ReadOverlay(f)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	var w io.Writer
	var f *os.File
	if o.RecordTeam != "" {
		var err error
		f, err = os.CreateTemp(filepath.Dir(*recordPath), ".dats-sim-*.jsonl")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		w = f
	}
	result, err := sim.Run(ctx, o, configs, overlay, w)
	if f != nil {
		err = errors.Join(err, f.Close())
		if err == nil {
			err = os.Rename(f.Name(), *recordPath)
		}
	}
	if err != nil {
		return err
	}
	if explicit["map-turn"] {
		fmt.Fprintf(out, "Causal map overlay through first arena at turn %d (seeded world; not a state replay)\n", *mapTurn)
	}
	if sim.IsSquad7(o.Profile) {
		fmt.Fprintf(out, "Profile %s, squad 7, first external immunity %d\n", o.Profile, o.Rules.SpawnImmunity)
	}
	if hard {
		fmt.Fprintln(out, "FirstExitTurn and Explored are measured only for our-*; EnemyLosses buckets use the lost mouse's carried coins (0-1 / 2+).")
	}
	if finals {
		fmt.Fprintln(out, "EnemyDeaths zones: edge >= R-100, center <= 35 (center takes priority), otherwise middle. GrossCoinDrops includes coins that may be recovered and counted again after another drop.")
	}
	var allTimes []time.Duration
	for _, r := range result.Rounds {
		fmt.Fprintf(out, "Seed %d, diameter %d, %d turns\n", r.Seed, o.Diameter, o.Turns)
		if err := table(out, r.Rows, hard, finals); err != nil {
			return err
		}
		if a := r.Relay; a != nil {
			fmt.Fprintf(out, "Relay seed=%d direct=%d ring=%d transfers=%d arrivals=%d probes=%d\n", r.Seed, a.Direct, a.Ring, a.Transfers, a.Arrivals, a.Probes)
		}
		if err := timing(out, r.TurnTimes); err != nil {
			return err
		}
		allTimes = append(allTimes, r.TurnTimes...)
	}
	if len(result.Rounds) > 1 {
		fmt.Fprintln(out, "Tournament")
		if err := table(out, result.Overall, hard, finals); err != nil {
			return err
		}
		return timing(out, allTimes)
	}
	return nil
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
