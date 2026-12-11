package api

import (
	"context"
	"math"
	"sync"
	"time"
)

const requestsPerSecond = 2.7

// With two initial tokens a bucket alone allows four calls in the first
// second. The rolling window also enforces the server's hard ceiling of three.
type limiter struct {
	mu      sync.Mutex
	tokens  float64
	updated time.Time
	recent  []time.Time
}

func newLimiter() *limiter { return &limiter{tokens: 2, updated: time.Now()} }
func (l *limiter) delay(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Concurrent callers can acquire the lock in a different order than
	// their samples of the clock. Never rewind the bucket.
	if now.Before(l.updated) {
		now = l.updated
	}
	l.tokens = math.Min(2, l.tokens+now.Sub(l.updated).Seconds()*requestsPerSecond)
	l.updated = now
	for len(l.recent) > 0 && now.Sub(l.recent[0]) >= time.Second {
		l.recent = l.recent[1:]
	}
	var delay time.Duration
	if l.tokens < 1 {
		delay = time.Duration(math.Ceil((1 - l.tokens) * float64(time.Second) / requestsPerSecond))
	}
	if len(l.recent) == 3 {
		delay = max(delay, l.recent[0].Add(time.Second).Sub(now))
	}
	if delay == 0 {
		l.tokens--
		l.recent = append(l.recent, now)
	}
	return delay
}
func (l *limiter) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d := l.delay(time.Now()); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		} else {
			return nil
		}
	}
}

// PairDelay is the time until two requests can start back to back. The live
// runner owns the client serially. The second slot is reserved for its move,
// even if the logs response and the planner both finish immediately.
func (l *limiter) pairDelay(now time.Time) time.Duration {
	return l.peekDelay(now, 2)
}

// A quote neither consumes a token nor shifts the rolling request window.
func (l *limiter) peekDelay(now time.Time, slots int) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.updated) {
		now = l.updated
	}
	tokens := math.Min(2, l.tokens+now.Sub(l.updated).Seconds()*requestsPerSecond)
	delay := time.Duration(math.Ceil((float64(slots) - tokens) * float64(time.Second) / requestsPerSecond))
	if i := len(l.recent) + slots - 4; i >= 0 {
		delay = max(delay, l.recent[i].Add(time.Second).Sub(now))
	}
	return max(0, delay)
}

func (c *Client) PreMoveLogDelay() time.Duration { return c.limit.pairDelay(time.Now()) }
func (c *Client) PostMoveDelay() time.Duration   { return c.limit.peekDelay(time.Now(), 1) }
