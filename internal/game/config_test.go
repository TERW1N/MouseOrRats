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
	want.SurveyWeights = &Weights{Coins: 15, Cheese: 14, Bag: 18, Boots: 42, Belt: 22, Armor: 17, Cap: 18, Frontier: 4, CenterProgress: 0.42}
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

func TestDashHotReload(t *testing.T) {
	f := ConfigFile{Path: filepath.Join(t.TempDir(), "bot.json")}
	for i, tc := range []struct {
		data          string
		on, selective bool
	}{
		{"{}", false, false},
		{`{"enableAntiVibecoderDash":false}`, false, false},
		{`{"enableAntiVibecoderDash":true,"selectiveDash":true}`, true, true},
		{"{}", false, false},
	} {
		if err := os.WriteFile(f.Path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(f.Path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := f.Reload(); err != nil || f.Value.EnableAntiVibecoderDash != tc.on || f.Value.SelectiveDash != tc.selective {
			t.Fatal(tc.data, err, f.Value)
		}
	}
}

func TestCombatHotReload(t *testing.T) {
	f := ConfigFile{Path: filepath.Join(t.TempDir(), "bot.json")}
	if c := DefaultConfig(); c.CombatMode != "off" || c.EnableAntiVibecoderDash {
		t.Fatal(c)
	}
	for i, mode := range []string{"ring_hunter", "hybrid", "invalid", "off", ""} {
		if err := os.WriteFile(f.Path, []byte(`{"combatMode":"`+mode+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(f.Path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		err := f.Reload()
		if mode == "invalid" {
			if err == nil || f.Value.CombatMode != "hybrid" {
				t.Fatal(err, f.Value)
			}
			continue
		}
		if mode == "" {
			mode = "off"
		}
		if err != nil || f.Value.CombatMode != mode || f.Value.EnableAntiVibecoderDash {
			t.Fatal(err, f.Value)
		}
	}
	for _, path := range []string{"../../logs/bot.json.finals_orig", "../../configs/bot.json"} {
		legacy := ConfigFile{Path: path}
		if err := legacy.Reload(); err != nil || legacy.Value.CombatMode != "off" || legacy.Value.EnableAntiVibecoderDash {
			t.Fatal(path, legacy.Value, err)
		}
	}
}

func TestV18FlagsReloadAndLegacy(t *testing.T) {
	flags := func(c Config) [6]bool {
		return [6]bool{c.EnableBallPathSafe, c.EnableStuckSoloRecall, c.EnableRelay, c.EnableRingRelay, c.EnableFogPocketFilter, c.EnableFastRimExit}
	}
	off, on := [6]bool{}, [6]bool{true, true, true, true, true, true}
	if flags(DefaultConfig()) != off || DefaultConfig().RelayRingArc != 320 {
		t.Fatal("experimental defaults")
	}
	f := ConfigFile{Path: filepath.Join(t.TempDir(), "bot.json")}
	for i, tc := range []struct {
		wire    string
		want    [6]bool
		invalid bool
	}{
		{`{"enableBallPathSafe":true,"enableStuckSoloRecall":true,"enableRelay":true,"enableRingRelay":true,"relayRingArc":650,"enableFogPocketFilter":true,"enableFastRimExit":true}`, on, false},
		{`{"enableRelay": "invalid"}`, on, true},
		{`{"combatMode":"hybrid"}`, off, false},
		{`{"enableRelay":true}`, [6]bool{false, false, true}, false},
		{`{"enableRelay":false}`, off, false},
	} {
		if err := os.WriteFile(f.Path, []byte(tc.wire), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(f.Path, at, at); err != nil {
			t.Fatal(err)
		}
		arc := 320
		if i < 2 {
			arc = 650
		}
		if err := f.Reload(); (err != nil) != tc.invalid || flags(f.Value) != tc.want || f.Value.RelayRingArc != arc {
			t.Fatal(i, err, flags(f.Value))
		}
	}
	for _, path := range []string{"../../configs/bot.json", "../../logs/bot.json.finals_orig"} {
		legacy := ConfigFile{Path: path}
		if err := legacy.Reload(); err != nil || flags(legacy.Value) != off {
			t.Fatal(path, err)
		}
	}
}
