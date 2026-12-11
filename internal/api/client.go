package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const DefaultBaseURL = "http://games-test.datsteam.dev"

type RawHTTP struct {
	TS             time.Time
	Status         int
	Latency        time.Duration
	ColdConnection bool // A move that opened a fresh connection is not a warm RTT sample.
	RawReq         json.RawMessage
	RawResp        json.RawMessage
	UnknownKeys    []string
	ParseErr       string
}
type Client struct {
	baseURL string
	token   string
	http    *http.Client
	limit   *limiter
}

func New(baseURL, token string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid DATS_BASE_URL")
	}
	if token == "" {
		return nil, errors.New("DATS_TOKEN is missing")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 4
	tr.DisableCompression = false
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{strings.TrimRight(baseURL, "/"), token, client, newLimiter()}, nil
}
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Raw exchanges contain only bodies. Also mask a server that echoes the
// credential in its error body, including JSON-escaped string values.
func (c *Client) safeBody(body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	if bytes.Contains(body, []byte{'\\'}) && json.Valid(body) {
		var v any
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if dec.Decode(&v) == nil {
			changed := false
			mask := func(s string) string {
				if strings.Contains(s, c.token) {
					changed = true
					return strings.ReplaceAll(s, c.token, "[redacted]")
				}
				return s
			}
			var visit func(any) any
			visit = func(x any) any {
				switch t := x.(type) {
				case string:
					return mask(t)
				case []any:
					for i := range t {
						t[i] = visit(t[i])
					}
				case map[string]any:
					clean := make(map[string]any, len(t))
					for k, v := range t {
						clean[mask(k)] = visit(v)
					}
					return clean
				}
				return x
			}
			v = visit(v)
			if changed {
				body, _ = json.Marshal(v)
			}
		}
	}
	return bytes.ReplaceAll(body, []byte(c.token), []byte("[redacted]"))
}
func (c *Client) exchange(ctx context.Context, method, path string, body, out any) (RawHTTP, error) {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return RawHTTP{}, err
		}
	}
	raw := RawHTTP{RawReq: c.safeBody(data)}
	if err := c.limit.wait(ctx); err != nil {
		return raw, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return raw, errors.New("could not create API request")
	}
	req.Header.Set("X-Auth-Token", c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var cold atomic.Bool
	if method == http.MethodPost {
		trace := &httptrace.ClientTrace{GotConn: func(c httptrace.GotConnInfo) { cold.Store(!c.Reused) }}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	if err := ctx.Err(); err != nil {
		return raw, err
	}
	start := time.Now()
	raw.TS = start
	res, err := c.http.Do(req)
	raw.ColdConnection = cold.Load()
	if err != nil {
		raw.Latency = time.Since(start)
		if ctx.Err() != nil {
			return raw, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return raw, context.DeadlineExceeded
		}
		return raw, errors.New(strings.ReplaceAll(err.Error(), c.token, "[redacted]"))
	}
	defer res.Body.Close()
	b, readErr := io.ReadAll(res.Body)
	raw.Latency, raw.Status = time.Since(start), res.StatusCode
	b = c.safeBody(b)
	raw.RawResp = b
	if !json.Valid(b) {
		// Preserve non-JSON error pages as literal text inside valid JSONL.
		raw.RawResp, _ = json.Marshal(string(b))
		raw.ParseErr = "response is not valid JSON"
	}
	if readErr != nil {
		raw.ParseErr = "incomplete HTTP body"
		if ctx.Err() != nil {
			return raw, ctx.Err()
		}
		if errors.Is(readErr, context.DeadlineExceeded) {
			return raw, context.DeadlineExceeded
		}
	}
	success := raw.Status >= 200 && raw.Status < 300
	schema := out
	if !success {
		if path == "/api/rounds" {
			schema = &scheduleError{}
		} else if path != "/api/move" {
			schema = &MoveResp{}
		}
	}
	if raw.ParseErr == "" {
		raw.UnknownKeys, err = UnknownKeys(b, schema)
		if err == nil {
			err = json.Unmarshal(b, schema)
		}
		if err != nil {
			raw.ParseErr = err.Error()
		}
	}
	if !success {
		return raw, fmt.Errorf("HTTP %d", raw.Status)
	}
	if raw.ParseErr != "" {
		return raw, errors.New(raw.ParseErr)
	}
	return raw, nil
}
func (c *Client) GetRounds(ctx context.Context) (r RoundsResp, raw RawHTTP, err error) {
	raw, err = c.exchange(ctx, "GET", "/api/rounds", nil, &r)
	return
}
func (c *Client) GetArena(ctx context.Context) (r ArenaResp, raw RawHTTP, err error) {
	raw, err = c.exchange(ctx, "GET", "/api/arena", nil, &r)
	if err == nil && r.RoundID == "" {
		raw.ParseErr = "arena has no roundId"
		err = errors.New(raw.ParseErr)
	}
	return
}
func (c *Client) PostMove(ctx context.Context, cmd MoveReq) (r MoveResp, raw RawHTTP, err error) {
	raw, err = c.exchange(ctx, "POST", "/api/move", cmd, &r)
	if err == nil && (r.Code != 0 || len(r.Errors) != 0) {
		err = fmt.Errorf("move rejected (code %d): %s", r.Code, strings.Join(r.Errors, ", "))
	}
	return
}
func (c *Client) GetLogs(ctx context.Context) (r []LogMessage, raw RawHTTP, err error) {
	raw, err = c.exchange(ctx, "GET", "/api/logs", nil, &r)
	return
}
