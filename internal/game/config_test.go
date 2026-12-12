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
	want.SurveyWeights = &Weights{Coins: 15, Cheese: 9, Bag: 45, Boots: 76, Belt: 40, Armor: 17, Cap: 12, Frontier: 4, CenterProgress: 0.16}
	want.BankWeights = &Weights{Coins: 32, Cheese: 30, Bag: 45, Boots: 128, Belt: 20, Armor: 17, Cap: 30, Frontier: 5, CenterProgress: 0.35}
	if err := f.Reload(); err != nil || !reflect.DeepEqual(f.Value, want) {
		t.Fatal(f.Value, err)
	}
	if Up.Delta() != (Point{0, -1}) || Down.Delta() != (Point{0, 1}) || Left.Delta() != (Point{-1, 0}) || Right.Delta() != (Point{1, 0}) {
		t.Fatal("direction convention")
	}
}

func TestV13FlagDefaultsAndExplicitFalse(t *testing.T) {
	flags := func(c Config) [5]bool {
		return [5]bool{c.EnableMacroNav, c.EnableDualScout, c.EnableTrip1PostExitRecall, c.EnablePreExitSoloRecall, c.EnableBankNow}
	}
	all := [5]bool{true, true, true, true, true}
	var fallback ConfigFile
	if err := fallback.Reload(); err != nil || flags(fallback.Value) != all || flags(DefaultConfig()) != all {
		t.Fatal(fallback, err)
	}
	for _, tc := range []struct {
		wire string
		want [5]bool
	}{
		{`{"carryThreshold":4}`, all},
		{`{"enableMacroNav":false,"enableDualScout":false,"enableTrip1PostExitRecall":false,"enablePreExitSoloRecall":false,"enableBankNow":false}`, [5]bool{}},
		{`{"enableBankNow":false}`, [5]bool{true, true, true, true, false}},
	} {
		f := ConfigFile{Path: filepath.Join(t.TempDir(), "bot.json")}
		if err := os.WriteFile(f.Path, []byte(tc.wire), 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.Reload(); err != nil || flags(f.Value) != tc.want {
			t.Fatal(tc, f.Value, err)
		}
	}
}

func TestPhaseWeightsInheritCommonAndRetainExplicitZero(t *testing.T) {
	for _, tc := range []struct {
		wire  string
		valid bool
	}{
		{`{"surveyWeights":{"coins":0},"weights":{"boots":82},"bankWeights":null}`, true},
		{`{"bankWeights":{"cap":-1}}`, false},
		{`{"surveyWeights":{"unrecognized":4}}`, false},
		{`{"macroSquadBudget":100000}`, false},
	} {
		f := ConfigFile{Path: filepath.Join(t.TempDir(), "bot.json")}
		if err := os.WriteFile(f.Path, []byte(tc.wire), 0600); err != nil {
			t.Fatal(err)
		}
		err := f.Reload()
		if (err == nil) != tc.valid {
			t.Fatal(tc.wire, err)
		}
		if !tc.valid {
			continue
		}
		if f.Value.SurveyWeights == nil || f.Value.SurveyWeights.Coins != 0 || f.Value.SurveyWeights.Boots != 82 || f.Value.Weights.Coins != DefaultConfig().Weights.Coins || f.Value.BankWeights != nil {
			t.Fatal(f.Value)
		}
	}
}
