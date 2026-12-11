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
func table(out io.Writer, rows []sim.Row) error {
	w := tabwriter.NewWriter(out, 0, 1, 2, ' ', 0)
	fmt.Fprintln(w, "Rank\tTeam\tScore\tTP\tNet/100\tDelivery\tAvgTrip\tKills\tLoss(H/B/E/S/R)\tInvalid\tEvacs\tWallStops\tDeliveredCoins")
	for _, r := range rows {
		l := r.Losses
		fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%s\t%s\t%d\t%d/%d/%d/%d/%d\t%d\t%d\t%d\t%d\n", r.Rank, r.Name, r.Score, r.TournamentPoints, value(r.NetPer100), value(r.DeliveryRatio), value(r.AvgTripTurns), r.Kills, l.Hatch, l.Ball, l.Enemy, l.Spawn, l.Recall, r.Invalid, r.Evacuated, r.WallStops, r.DeliveredCoins)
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
	fs.StringVar(&o.Profile, "profile", o.Profile, "map and rules profile: default or live")
	fs.StringVar(&o.Strategy, "strategy", o.Strategy, "our-0 stack: v11 or v12")
	fs.BoolVar(&o.MeasureTurns, "timing", true, "measure elapsed time of each complete simulator turn")
	fs.IntVar(&o.Diameter, "diameter", o.Diameter, "odd board diameter")
	fs.IntVar(&o.Turns, "turns", o.Turns, "turns in a round")
	fs.IntVar(&o.Teams, "teams", o.Teams, "participants including our bots")
	fs.IntVar(&o.Rounds, "rounds", o.Rounds, "number of seeds")
	fs.IntVar(&o.Workers, "workers", o.Workers, "concurrent rounds")
	fs.Int64Var(&o.Seed, "seed", o.Seed, "first round seed")
	mapPath := fs.String("map-jsonl", "", "overlay arena observations from a recording")
	configPaths := fs.String("configs", "configs/bot.json", "one or two comma-separated bot configurations")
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
	fs.Float64Var(&d.Coin, "coin-density", d.Coin, "peripheral coins per cell")
	fs.Float64Var(&d.Cheese, "cheese-density", d.Cheese, "peripheral cheese per cell")
	fs.Float64Var(&d.Gear, "gear-density", d.Gear, "equipment bags per cell")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	preset := sim.ProfileDefaults(o.Profile)
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["diameter"] {
		o.Diameter = preset.Diameter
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
		overlay, err = sim.ReadOverlay(f)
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
	var allTimes []time.Duration
	for _, r := range result.Rounds {
		fmt.Fprintf(out, "Seed %d, diameter %d, %d turns\n", r.Seed, o.Diameter, o.Turns)
		if err := table(out, r.Rows); err != nil {
			return err
		}
		if err := timing(out, r.TurnTimes); err != nil {
			return err
		}
		allTimes = append(allTimes, r.TurnTimes...)
	}
	if len(result.Rounds) > 1 {
		fmt.Fprintln(out, "Tournament")
		if err := table(out, result.Overall); err != nil {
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
