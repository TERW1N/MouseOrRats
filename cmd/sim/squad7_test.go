package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"datsescape/internal/game"
)

func TestSquad7CLI(t *testing.T) {
	p := config(t)
	for _, tc := range []struct {
		flags string
		want  string
		ok    bool
	}{
		{"-profile live-finals-7x7", "first external immunity 7", true},
		{"-profile live-finals-7x7 -spawn-immunity=8", "first external immunity 8", true},
		{"-spawn-immunity=7 -profile live-finals-7x7", "first external immunity 7", true},
		{"-profile live-finals-7x7-s8", "first external immunity 7", true},
		{"-spawn-immunity=8 -profile live-finals-7x7-s8", "first external immunity 8", true},
		{"-profile live-finals-7x7-s8 -spawn-immunity=9", "-spawn-immunity", false},
		{"-profile live-finals -spawn-immunity=7", "-spawn-immunity", false},
		{"-profile live-finals-7x7 -spawn-immunity=0", "-spawn-immunity", false},
		{"-profile live-finals-7x7 -spawn-immunity=9", "-spawn-immunity", false},
		{"-profile live-finals-7x7 -map-jsonl never-opened.jsonl", "requires -map-turn", false},
	} {
		var b bytes.Buffer
		args := append(strings.Fields(tc.flags), "-diameter", "151", "-teams", "5", "-mirror", "1", "-turns", "3", "-rounds", "1", "-workers", "1", "-timing=false", "-config", p)
		err := run(context.Background(), args, &b, &b)
		if !tc.ok {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(tc.flags, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(tc.flags, err)
		}
		for _, mark := range []string{tc.want, "squad 7", "mirror-0", "mid_camper-0", "edge_hunter-0", "center_pack-0", "EnemyDeaths(Edge/Middle/Center)"} {
			if !strings.Contains(b.String(), mark) {
				t.Fatal(tc.flags, mark, b.String())
			}
		}
	}
}

func TestSpeed8CLIRecording(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s8.jsonl")
	args := []string{"-profile", "live-finals-7x7-s8", "-diameter", "151", "-teams", "2", "-turns", "1",
		"-rounds", "1", "-config", config(t), "-record-team", "our-0", "-record-out", path}
	var out bytes.Buffer
	if err := run(context.Background(), args, &out, &out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var first struct {
		RawResp game.Snapshot
	}
	if err := json.NewDecoder(f).Decode(&first); err != nil {
		t.Fatal(err)
	}
	if len(first.RawResp.Mice) != 7 {
		t.Fatalf("recorded %d mice, want 7", len(first.RawResp.Mice))
	}
	for _, m := range first.RawResp.Mice {
		if m.Speed != 8 {
			t.Fatalf("CLI did not propagate profile speed: %+v", m)
		}
	}
}
