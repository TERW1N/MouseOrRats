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
