package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"datsescape/internal/api"
	"datsescape/internal/record"
)

func TestDotenvAndOverrides(t *testing.T) {
	t.Setenv("DATS_TOKEN", "")
	t.Setenv("DATS_BASE_URL", "")
	temp := filepath.Join(t.TempDir(), "settings.fixture")
	token := rand.Text()
	if err := os.WriteFile(temp, []byte("# local\nexport DATS_TOKEN='"+token+"' # ignored\nDATS_BASE_URL = http://mock.invalid # local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, url, err := settings(temp, "")
	if err != nil || got != token || url != "http://mock.invalid" {
		t.Fatal("dotenv fallback failed")
	}
	fromEnv := rand.Text()
	t.Setenv("DATS_TOKEN", fromEnv)
	t.Setenv("DATS_BASE_URL", "https://env.invalid")
	got, url, err = settings(temp, "")
	if err != nil || got != fromEnv || url != "https://env.invalid" {
		t.Fatal("environment precedence")
	}
	_, url, err = settings(temp, "http://flag.invalid")
	if err != nil || url != "http://flag.invalid" {
		t.Fatal("flag precedence")
	}
	t.Setenv("DATS_BASE_URL", "")
	_, url, err = settings(temp+".missing", "")
	if err != nil || url != api.DefaultBaseURL {
		t.Fatal("default endpoint")
	}
}
func TestReplayCLIWithRealSampleWithoutCredentials(t *testing.T) {
	t.Setenv("DATS_TOKEN", "")
	s, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(record.Entry{Kind: "arena", HTTPStatus: 200, RawResp: s})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample.jsonl")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	err = run(context.Background(), []string{"-mode", "replay", "-config", "../../configs/bot.json", "-replay-file", path}, &out, &diag)
	if err != nil || !strings.Contains(out.String(), "[362] mice=5") || !strings.Contains(out.String(), `"roundId":"18510-1e793d"`) || diag.Len() != 0 {
		t.Fatal(err, out.String(), diag.String())
	}
}
