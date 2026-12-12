package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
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
