package game

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestConfigReloadKeepsLastValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot.json")
	f := ConfigFile{Path: path}
	write := func(data string, sec int64) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(sec, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"carryThreshold":3}`, 1)
	if err := f.Reload(); err != nil || f.Value.CarryThreshold != 3 || f.Value.InitialRadius != 442 {
		t.Fatal(f.Value, err)
	}
	for i, b := range []string{"{", `{"carryThreshold":0}`, "{} {}", "null", `{"unknown":1}`, `{"radialWeight":-0.1}`, `{"priorCenter":[450]}`} {
		write(b, int64(i+2))
		if f.Reload() == nil || f.Value.CarryThreshold != 3 {
			t.Fatal("bad config replaced prior value")
		}
	}
	write(`{"carryThreshold":5,"enableRecall":false,"priorCenter":null,"radialWeight":0}`, 9)
	if err := f.Reload(); err != nil || f.Value.CarryThreshold != 5 || f.Value.EnableRecall || f.Value.PriorCenter != nil || f.Value.RadialWeight != 0 {
		t.Fatal(f.Value, err)
	}
	write(`{"carryThreshold":2}`, 9)
	if err := f.Reload(); err != nil || f.Value.CarryThreshold != 5 {
		t.Fatal("same mtime triggered reload")
	}
}
func TestShippedConfigAndDirections(t *testing.T) {
	f := ConfigFile{Path: "../../configs/bot.json"}
	want := DefaultConfig()
	want.PriorCenter, want.InitialRadius, want.RadialWeight = &Point{455, 455}, 442, 2.2
	want.Weights.CenterProgress = 0.35
	if err := f.Reload(); err != nil || !reflect.DeepEqual(f.Value, want) {
		t.Fatal(f.Value, err)
	}
	if Up.Delta() != (Point{0, -1}) || Down.Delta() != (Point{0, 1}) || Left.Delta() != (Point{-1, 0}) || Right.Delta() != (Point{1, 0}) {
		t.Fatal("direction convention")
	}
}
