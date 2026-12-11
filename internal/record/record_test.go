package record

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotationFlushAndLargeLineReplay(t *testing.T) {
	dir := t.TempDir()
	r := New(dir)
	large := strings.Repeat("x", 140000)
	b, _ := json.Marshal(large)
	first := Entry{Kind: "logs", RoundID: "r/one", TurnNo: 7, RawResp: b}
	if err := r.Append(first); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "r_one_*.jsonl"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || len(data) < len(large) || data[len(data)-1] != '\n' {
		t.Fatal("not flushed", err)
	}
	if err := r.Append(Entry{RoundID: "two", TurnNo: 0, Kind: "tick_summary"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	files, _ = filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 2 {
		t.Fatal(files)
	}
	read := 0
	err = Read(bytes.NewReader(data), func(e Entry) error {
		if e.RoundID != first.RoundID || e.Kind != "logs" || !bytes.Equal(e.RawResp, b) || e.UnknownKeys == nil {
			t.Fatal("raw exchange lost")
		}
		read++
		return nil
	})
	if err != nil || read != 1 {
		t.Fatal(read, err)
	}
	err = Read(strings.NewReader(string(data)+"{"), func(Entry) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatal(err)
	}
}
