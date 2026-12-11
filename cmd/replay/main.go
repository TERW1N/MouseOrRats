package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"datsescape/internal/game"
	"datsescape/internal/runner"
	"datsescape/internal/sim"
	"datsescape/internal/strategy"
)

func run(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mode := fs.String("mode", "", "decisions | transition | hybrid")
	path := fs.String("in", "", "path to a local JSONL file")
	cfgPath := fs.String("config", "", "local config JSON (default: built-in configuration)")
	round := fs.String("round", "", "full round ID for transition or hybrid")
	from := fs.Int("from-turn", -1, "first transition to compare")
	through := fs.Int("through-turn", -1, "last transition to compare; required for hybrid")
	profile := fs.String("profile", "live", "simulator rules profile: live or default")
	diameter := fs.Int("diameter", 0, "hybrid diameter or explicit fallback when the transition log has no size")
	turns := fs.Int("turns", 50, "synthetic hybrid rounds' turn limit")
	teams := fs.Int("teams", 4, "synthetic hybrid team count")
	seed := fs.Int64("seed", 42, "synthetic hybrid seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *path == "" {
		return fmt.Errorf("provide -in with a local JSONL file")
	}
	if *profile != "live" && *profile != "default" {
		return fmt.Errorf("unknown profile %q", *profile)
	}
	if *through >= 0 && *from >= 0 && *through < *from {
		return fmt.Errorf("through-turn precedes from-turn")
	}
	if *diameter < 0 || *diameter > 2049 {
		return fmt.Errorf("diameter must be within 0..2049")
	}
	input, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer input.Close()
	modeOpts := sim.ProfileDefaults(*profile)
	switch *mode {
	case "decisions":
		if *round != "" || *from >= 0 || *through >= 0 || *diameter != 0 {
			return fmt.Errorf("decisions uses the whole recording; those filters apply to simulator modes")
		}
		cfg, err := readConfiguration(*cfgPath)
		if err != nil {
			return err
		}
		return runner.Decisions(ctx, input, out, &strategy.Planner{}, cfg)
	case "transition":
		return sim.ReplayTransitions(ctx, input, out, sim.TransitionOptions{RoundID: *round, FromTurn: *from, ThroughTurn: *through, Diameter: *diameter, Rules: modeOpts.Rules})
	case "hybrid":
		if *round == "" || *through < 0 || *from >= 0 {
			return fmt.Errorf("hybrid requires -round and -through-turn, without -from-turn")
		}
		if *turns < 1 || *turns > 1200 || *teams < 1 || *teams > 70 {
			return fmt.Errorf("hybrid requires 1..1200 turns and 1..70 teams")
		}
		ov, err := sim.ReadOverlayWithOptions(input, sim.OverlayOptions{RoundID: *round, ThroughTurn: *through, UseCutoff: true})
		if err != nil {
			return err
		}
		if *diameter != 0 {
			modeOpts.Diameter = *diameter
		}
		modeOpts.Seed, modeOpts.Turns, modeOpts.Teams, modeOpts.Rounds, modeOpts.Workers = *seed, *turns, *teams, 1, 1
		modeOpts.MeasureTurns = false
		cfg, err := readConfiguration(*cfgPath)
		if err != nil {
			return err
		}
		result, err := sim.Run(ctx, modeOpts, []game.Config{cfg}, ov, nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Mode        string `json:"mode"`
			SourceRound string `json:"sourceRound"`
			ThroughTurn int    `json:"throughTurn"`
			Seed        int64  `json:"seed"`
			Synthetic   bool   `json:"synthetic"`
			Result      any    `json:"result"`
		}{"hybrid", *round, *through, *seed, true, result})
	default:
		return fmt.Errorf("provide -mode decisions, transition or hybrid")
	}
}
func readConfiguration(path string) (game.Config, error) {
	if path == "" {
		return game.DefaultConfig(), nil
	}
	c := game.ConfigFile{Path: path}
	err := c.Reload()
	return c.Value, err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
