package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"datsescape/internal/game"
)

func TestSampleArena(t *testing.T) {
	b, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	var a ArenaResp
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	keys, err := UnknownKeys(b, a)
	if err != nil || len(keys) != 0 {
		t.Fatalf("schema drift: %v, %v", keys, err)
	}
	want := []game.Point{{529, 891}, {528, 891}, {530, 892}, {530, 891}, {529, 892}}
	if a.RoundID != "18510-1e793d" || a.TurnNo != 362 || a.NextTurnIn != .86 || len(a.Mice) != len(want) {
		t.Fatalf("arena header or squad size differs")
	}
	ids := map[string]bool{}
	for i, m := range a.Mice {
		if m.Position != want[i] || m.HP != 100 || m.Speed != 5 || m.Facing != game.Up || m.ID == "" || ids[m.ID] {
			t.Fatalf("mouse %d: %+v", i, m)
		}
		ids[m.ID] = true
	}
}
func TestUnknownKeysNestedArrays(t *testing.T) {
	raw := []byte(`{"score":1,"bags":[{"coins":3,"cap":1}],"enemy":[{"teamId":"a","trail":[1],"equipment":{"future":4}}],"mice":[{"pocket":{"extra":0}}],"traps":[{"time":0}],"moves":[{"why":"?"}],"trapEvents":[{"end":1}]}`)
	keys, err := UnknownKeys(raw, ArenaResp{})
	want := []string{"enemy[].equipment.future", "enemy[].trail", "mice[].pocket.extra", "moves[].why", "score", "trapEvents[].end", "traps[].time"}
	if err != nil || !slices.Equal(keys, want) {
		t.Fatalf("%v %v", keys, err)
	}
	if _, err := UnknownKeys([]byte("{"), ArenaResp{}); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestEnemyWalkedWireAndArena(t *testing.T) {
	enemy := EnemyMouse{Mouse: Mouse{ID: "scout"}, Walked: [][2]int{{12, 7}, {12, 8}}}
	data, err := json.Marshal(map[string]any{"enemy": []EnemyMouse{enemy}})
	if err != nil {
		t.Fatal(err)
	}
	var arena ArenaResp
	if err := json.Unmarshal(data, &arena); err != nil || len(arena.Enemy) != 1 ||
		!slices.Equal(arena.Enemy[0].Walked, []game.Point{{12, 7}, {12, 8}}) {
		t.Fatal(arena.Enemy, err)
	}
	if keys, err := UnknownKeys(data, arena); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
	extra := []byte(`{"enemy":[{"walked":[[1,2]],"nextPath":[[1,3]]}]}`)
	if keys, err := UnknownKeys(extra, arena); err != nil || !slices.Equal(keys, []string{"enemy[].nextPath"}) {
		t.Fatal(keys, err)
	}
}
func TestLimiterBurstRollingWindowAndCancellation(t *testing.T) {
	l := newLimiter()
	t0 := l.updated
	if l.delay(t0) != 0 || l.delay(t0) != 0 {
		t.Fatal("missing two-token burst")
	}
	d := l.delay(t0)
	if d < 370*time.Millisecond || d > 371*time.Millisecond || l.delay(t0.Add(d)) != 0 {
		t.Fatalf("2.7/s delay %v", d)
	}
	next := t0.Add(2 * d)
	if d := l.delay(next); d != t0.Add(time.Second).Sub(next) {
		t.Fatalf("sliding window delay %v", d)
	}
	if l.delay(t0.Add(time.Second)) != 0 {
		t.Fatal("did not release next slot")
	}
	l = newLimiter()
	l.delay(time.Now())
	l.delay(time.Now())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := l.wait(ctx); err != context.DeadlineExceeded {
		t.Fatalf("wait cancellation: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestPostDeadlineDistinguishesWireFromLimiter(t *testing.T) {
	for _, phase := range []string{"limiter", "headers", "body"} {
		t.Run(phase, func(t *testing.T) {
			c, err := New("http://fixture.invalid", rand.Text())
			if err != nil {
				t.Fatal(err)
			}
			called := false
			c.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
				called = true
				if phase == "headers" {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(iotest.ErrReader(context.DeadlineExceeded))}, nil
			})
			if phase == "limiter" {
				c.limit.delay(time.Now())
				c.limit.delay(time.Now())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, raw, err := c.PostMove(ctx, MoveReq{})
			if !errors.Is(err, context.DeadlineExceeded) || called != (phase != "limiter") ||
				raw.TS.IsZero() == called || (raw.Latency > 0) != called {
				t.Fatalf("phase=%s called=%v start=%v latency=%v err=%v", phase, called, raw.TS, raw.Latency, err)
			}
		})
	}
}
func TestAPIExchanges(t *testing.T) {
	token := rand.Text()
	c, err := New("http://game.invalid", token)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tr := c.http.Transport.(*http.Transport)
	if tr.MaxIdleConnsPerHost != 4 || tr.DisableCompression || tr.DisableKeepAlives || c.http.Timeout != 3*time.Second {
		t.Fatal("transport settings differ")
	}
	sample, err := os.ReadFile("../../testdata/sample_arena.json")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-Auth-Token") != token {
			t.Fatal("missing auth header")
		}
		rec := httptest.NewRecorder()
		switch req.URL.Path {
		case "/api/rounds":
			io.WriteString(rec, `{"eventId":"t","rounds":[{"name":"test","status":"active","startAt":"2026-12-11T10:00:00Z","endAt":"2026-12-11T11:00:00Z","repeat":1,"duration":3600}]}`)
		case "/api/arena":
			rec.Write(sample)
		case "/api/logs":
			io.WriteString(rec, `[{"message":"ok","time":"now"}]`)
		case "/api/move":
			if req.Method != "POST" || req.Header.Get("Content-Type") != "application/json" {
				t.Fatal("wrong method/content type")
			}
			b, _ := io.ReadAll(req.Body)
			if string(b) != `{"roundId":"r","turnNo":0,"mice":[{"id":"m","heal":1}]}` {
				t.Fatalf("command wire format: %s", b)
			}
			io.WriteString(rec, `{"code":0,"errors":[]}`)
		default:
			t.Fatal("unknown endpoint")
		}
		return rec.Result(), nil
	})
	ctx := context.Background()
	rounds, raw, err := c.GetRounds(ctx)
	if err != nil || len(rounds.Rounds) != 1 || len(raw.UnknownKeys) != 0 {
		t.Fatal(rounds, raw, err)
	}
	arena, raw, err := c.GetArena(ctx)
	if err != nil || len(arena.Mice) != 5 || string(raw.RawResp) != string(sample) {
		t.Fatal("arena exchange", err)
	}
	move, raw, err := c.PostMove(ctx, MoveReq{RoundID: "r", Mice: []MouseCmd{{ID: "m", Heal: 1}}})
	if err != nil || move.Code != 0 || raw.Status != 200 || len(raw.RawReq) == 0 {
		t.Fatal(move, raw, err)
	}
	logs, raw, err := c.GetLogs(ctx)
	if err != nil || len(logs) != 1 || len(raw.UnknownKeys) != 0 {
		t.Fatal(logs, raw, err)
	}
}
func TestHTTPKeepAlive(t *testing.T) {
	// A real HTTP/1.1 transport over a pipe also works on hosts prohibiting
	// local listening sockets. A second dial would mean keep-alive failed.
	c, err := New("http://game.invalid", rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	client, server := net.Pipe()
	defer server.Close()
	tr := c.http.Transport.(*http.Transport)
	tr.Proxy = nil
	tr.DialContext = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	done := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(server)
		for range 2 {
			r, e := http.ReadRequest(reader)
			if e != nil {
				done <- e
				return
			}
			r.Body.Close()
			if _, e = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n[]"); e != nil {
				done <- e
				return
			}
		}
		done <- nil
	}()
	for range 2 {
		if _, _, err := c.GetLogs(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestErrorBodyAndCredentialRedaction(t *testing.T) {
	token := rand.Text()
	c, _ := New("http://game.invalid", token)
	c.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		r := httptest.NewRecorder()
		r.WriteHeader(400)
		io.WriteString(r, "bad turn "+token)
		return r.Result(), nil
	})
	_, raw, err := c.GetArena(context.Background())
	if err == nil || raw.ParseErr == "" || !json.Valid(raw.RawResp) || strings.Contains(string(raw.RawResp), token) || !strings.Contains(string(raw.RawResp), "bad turn") {
		t.Fatal("unsafe or lost error body")
	}
	escaped := strings.ReplaceAll(token, token[:1], `\u00`+hexByte(token[0]))
	rawJSON := []byte(`{"errors":["` + escaped + `"]}`)
	if got := string(c.safeBody(rawJSON)); !strings.Contains(got, "[redacted]") {
		t.Fatal("escaped credential not masked")
	}
}
func TestMoveReturnsTypedRejection(t *testing.T) {
	c, _ := New("http://game.invalid", rand.Text())
	c.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		r := httptest.NewRecorder()
		r.WriteHeader(http.StatusBadRequest)
		io.WriteString(r, `{"code":7,"errors":["turn mismatch"],"extra":true}`)
		return r.Result(), nil
	})
	move, raw, err := c.PostMove(context.Background(), MoveReq{})
	if err == nil || raw.Status != 400 || move.Code != 7 || !slices.Equal(move.Errors, []string{"turn mismatch"}) ||
		!slices.Equal(raw.UnknownKeys, []string{"extra"}) {
		t.Fatal(move, raw, err)
	}
}
func hexByte(v byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[v>>4], digits[v&15]})
}

func TestLootStackWireForms(t *testing.T) {
	var a ArenaResp
	data := []byte(`{"coins":[[438,16],[7,8,4],[1,2,0]],"cheese":[[485,20],[3,4,2],[5,6,-7]]}`)
	if err := json.Unmarshal(data, &a); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Coins, []LootStack{{438, 16, 1}, {7, 8, 4}, {1, 2, 1}}) ||
		!slices.Equal(a.Cheese, []LootStack{{485, 20, 1}, {3, 4, 2}, {5, 6, 1}}) {
		t.Fatal(a.Coins, a.Cheese)
	}
	for _, bad := range []string{"[]", "[1]", "[1,2,3,4]", `["x",1]`, "null"} {
		var stack LootStack
		if json.Unmarshal([]byte(bad), &stack) == nil {
			t.Fatal("invalid stack accepted", bad)
		}
	}
	var cmd MoveReq
	if err := json.Unmarshal([]byte(`{"turnNo":2,"mice":[],"changeRespawn":true}`), &cmd); err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(cmd)
	if err != nil || strings.Contains(string(wire), "changeRespawn") {
		t.Fatal(string(wire), err)
	}
}

// SetTransportForTest keeps the production exchange and quota paths while
// letting the external runner integration test serve requests in memory.
func SetTransportForTest(c *Client, transport http.RoundTripper) { c.http.Transport = transport }
