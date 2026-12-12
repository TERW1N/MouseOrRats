package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"datsescape/internal/record"
)

func config(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "preset.json")
	if err := os.WriteFile(p, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
func TestCLI(t *testing.T) {
	p := config(t)
	outPath := filepath.Join(t.TempDir(), "replay.jsonl")
	var buf bytes.Buffer
	args := []string{"-diameter", "101", "-turns", "3", "-teams", "4", "-rounds", "2", "-workers", "2", "-configs", p + "," + p, "-record-team", "our-1", "-record-out", outPath}
	if err := run(context.Background(), args, &buf, &buf); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Seed 42", "Seed 43", "Tournament", "our-1", "speed_farmer-0", "null"} {
		if !strings.Contains(buf.String(), s) {
			t.Fatal(buf.String())
		}
	}
	f, err := os.Open(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	count := 0
	if err := record.Read(f, func(e record.Entry) error {
		if e.Kind == "arena" {
			count++
		}
		return nil
	}); err != nil || count != 6 {
		t.Fatal(err, count)
	}
}
func TestCLIValidation(t *testing.T) {
	p := config(t)
	dest := filepath.Join(t.TempDir(), "previous.jsonl")
	if err := os.WriteFile(dest, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		name string
		args []string
	}{
		{"even_size", []string{"-diameter", "100"}}, {"bad_team", []string{"-record-team", "missing", "-record-out", dest}}, {"three_configs", []string{"-configs", p + "," + p + "," + p}},
		{"negative_density", []string{"-ball-density", "-1"}}, {"zero_workers", []string{"-workers", "0"}},
	} {
		t.Run(v.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := run(context.Background(), append([]string{"-configs", p}, v.args...), &buf, &buf); err == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
	b, err := os.ReadFile(dest)
	if err != nil || string(b) != "previous" {
		t.Fatal(string(b), err)
	}
}

func TestLiveHardProfileOutputIsOptIn(t *testing.T) {
	p := config(t)
	for _, profile := range []string{"default", "live", "live-hard"} {
		var buf bytes.Buffer
		args := []string{"-profile", profile, "-diameter", "101", "-turns", "2", "-teams", "2", "-rounds", "1", "-timing=false", "-configs", p}
		if err := run(context.Background(), args, &buf, &buf); err != nil {
			t.Fatalf("profile=%s: %v", profile, err)
		}
		s := buf.String()
		if !strings.Contains(s, "Seed 42, diameter 101, 2 turns") || strings.Contains(s, "Seed 43") {
			t.Fatalf("explicit flags not respected: %s", s)
		}
		for _, k := range []string{"FirstExitTurn", "MinDist", "Explored", "EnemyLosses(0-1/2+)", "rim_hunter-0"} {
			if strings.Contains(s, k) != (profile == "live-hard") {
				t.Fatalf("profile=%s marker=%s: %s", profile, k, s)
			}
		}
	}
}

func TestLiveHardRequiresAnchorForRecordedMap(t *testing.T) {
	var buf bytes.Buffer
	err := run(context.Background(), []string{"-profile", "live-hard", "-map-jsonl", "never-opened.jsonl"}, &buf, &buf)
	if err == nil || !strings.Contains(err.Error(), "requires -map-turn") {
		t.Fatal(err)
	}
}

func TestLiveFinalsCLI(t *testing.T) {
	p := config(t)
	var buf bytes.Buffer
	// Big enough for our team, 15 actual mirrors and each archetype.
	args := []string{"-profile", "live-finals", "-diameter", "151", "-turns", "3", "-teams", "19", "-rounds", "2", "-workers", "1", "-timing=false", "-mirror", "15", "-configs", p}
	if err := run(context.Background(), args, &buf, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, mark := range []string{"Tournament", "EnemyDeaths(Edge/Middle/Center)", "GrossCoinDrops(Ball/Hatch/Enemy)", "mid_camper-0", "edge_hunter-0", "center_pack-0", "mirror-14"} {
		if !strings.Contains(out, mark) {
			t.Fatalf("missing %q: %s", mark, out)
		}
	}
}

func TestLiveFinalsCLIRejectsInvalidInputs(t *testing.T) {
	p := config(t)
	for _, c := range []struct {
		args   []string
		marker string
	}{
		{[]string{"-profile", "live-hard", "-mirror", "1"}, "-mirror requires"},
		{[]string{"-profile", "live-finals", "-map-jsonl", "never-opened.jsonl"}, "requires -map-turn"},
		{[]string{"-profile", "live-finals", "-teams", "2", "-mirror", "2"}, "mirror"},
	} {
		var buf bytes.Buffer
		err := run(context.Background(), append([]string{"-configs", p}, c.args...), &buf, &buf)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), c.marker) {
			t.Fatalf("args %v: %v", c.args, err)
		}
	}
}
