package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/runner"
	"datsescape/internal/strategy"
)

// Read only the two supported keys. Nothing from the file is evaluated or
// included in diagnostics, including malformed or unrelated lines.
func settings(path, override string) (token, base string, err error) {
	token, base = os.Getenv("DATS_TOKEN"), os.Getenv("DATS_BASE_URL")
	if override != "" {
		base = override
	}
	if token == "" || base == "" {
		f, e := os.Open(path)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", "", errors.New("cannot open dotenv file")
		}
		if e == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
				if !ok {
					continue
				}
				key, value = strings.TrimSpace(key), strings.TrimSpace(value)
				if strings.HasPrefix(value, "'") || strings.HasPrefix(value, "\"") {
					val, _, closed := strings.Cut(value[1:], value[:1])
					if !closed {
						continue
					}
					value = val
				} else if i := strings.Index(value, " #"); i >= 0 {
					value = strings.TrimSpace(value[:i])
				}
				switch key {
				case "DATS_TOKEN":
					if token == "" {
						token = value
					}
				case "DATS_BASE_URL":
					if base == "" {
						base = value
					}
				}
			}
			if sc.Err() != nil {
				return "", "", errors.New("cannot read dotenv file")
			}
		}
	}
	if base == "" {
		base = api.DefaultBaseURL
	}
	return token, base, nil
}
func run(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("bot", flag.ContinueOnError)
	flags.SetOutput(stderr)
	config := flags.String("config", "configs/bot.json", "strategy configuration")
	dir := flags.String("record-dir", "logs", "JSONL recording directory")
	url := flags.String("base-url", "", "API base URL (overrides DATS_BASE_URL)")
	mode := flags.String("mode", "run", "run or replay")
	replay := flags.String("replay-file", "", "local JSONL file for replay")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg := &game.ConfigFile{Path: *config}
	if err := cfg.Reload(); err != nil {
		return fmt.Errorf("load initial config: %w", err)
	}
	planner := new(strategy.Planner)
	switch *mode {
	case "replay":
		if *replay == "" {
			return errors.New("replay requires -replay-file")
		}
		f, err := os.Open(*replay)
		if err != nil {
			return err
		}
		defer f.Close()
		return runner.Replay(ctx, f, out, planner, cfg.Value)
	case "run":
		token, base, err := settings(".env", *url)
		if err != nil {
			return err
		}
		client, err := api.New(base, token)
		if err != nil {
			return err
		}
		defer client.Close()
		r := runner.Runner{BaseURL: base, API: client, Config: cfg, Planner: planner, Recorder: record.New(*dir), Out: out, Log: log.New(stderr, "", log.Ltime)}
		return r.Run(ctx)
	default:
		return errors.New("-mode must be run or replay")
	}
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
