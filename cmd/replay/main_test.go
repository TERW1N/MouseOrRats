package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunOfflineModes(t *testing.T) {
	const input = `{"kind":"arena","roundId":"fixture","turnNo":4,"httpStatus":200,"rawResp":{"roundId":"fixture","turnNo":4,"size":[101,101],"cells":[[44,52],[43,52]],"mice":[{"id":"one","position":[44,52],"hp":100,"speed":5,"facing":"left"}]}}
{"kind":"move","roundId":"fixture","turnNo":4,"httpStatus":200,"rawReq":{"roundId":"fixture","turnNo":4,"mice":[{"id":"one","path":[[43,52]]}]},"rawResp":{"code":0,"errors":[]}}
{"kind":"arena","roundId":"fixture","turnNo":5,"httpStatus":200,"rawResp":{"roundId":"fixture","turnNo":5,"size":[101,101],"cells":[[44,52],[43,52]],"mice":[{"id":"one","position":[43,52],"hp":100,"speed":5,"facing":"left"}]}}
`
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode   string
		flags  []string
		field  string
		expect any
	}{
		{"decisions", nil, "turnNo", float64(4)},
		{"transition", []string{"-round", "fixture", "-from-turn", "4", "-through-turn", "4"}, "status", "conditional_partial"},
		{"hybrid", []string{"-round", "fixture", "-through-turn", "4", "-diameter", "101", "-turns", "2", "-teams", "4"}, "synthetic", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var out, stderr bytes.Buffer
			args := append([]string{"-mode", tc.mode, "-in", path}, tc.flags...)
			if err := run(context.Background(), args, &out, &stderr); err != nil {
				t.Fatal(err, stderr.String())
			}
			doc := map[string]any{}
			if err := json.NewDecoder(&out).Decode(&doc); err != nil {
				t.Fatal(err)
			}
			if doc[tc.field] != tc.expect {
				t.Fatalf("got %v; expected %v", doc[tc.field], tc.expect)
			}
		})
	}
	var no bytes.Buffer
	if err := run(context.Background(), []string{"-mode", "hybrid", "-in", path}, &no, &no); err == nil || !strings.Contains(err.Error(), "through-turn") {
		t.Fatalf("expected explicit hybrid cutoff, got %v", err)
	}
}
