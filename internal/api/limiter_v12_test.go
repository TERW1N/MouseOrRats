package api

import (
	"testing"
	"time"
)

func TestReservePairForLogsAndImmediateMove(t *testing.T) {
	at := time.Unix(100, 0)
	l := &limiter{tokens: 2, updated: at}
	if l.delay(at) != 0 {
		t.Fatal("arena")
	}
	d := l.pairDelay(at)
	if d < 370*time.Millisecond || d > 371*time.Millisecond {
		t.Fatal("pair would borrow POST token", d)
	}
	now := at.Add(d)
	if l.pairDelay(now) != 0 || l.delay(now) != 0 || l.delay(now) != 0 {
		t.Fatal("POST waited after logs")
	}
	if l.delay(now) <= 0 || l.pairDelay(now) < time.Second {
		t.Fatal("rolling window was not reserved")
	}
}

func TestPostMoveQuoteDoesNotConsumeToken(t *testing.T) {
	at := time.Unix(100, 0)
	l := &limiter{tokens: 2, updated: at}
	for range 2 {
		if l.peekDelay(at, 1) != 0 || l.peekDelay(at, 1) != 0 || l.delay(at) != 0 {
			t.Fatal("quote spent an available token")
		}
	}
	wait := l.peekDelay(at, 1)
	if wait < 370*time.Millisecond || wait > 371*time.Millisecond || l.delay(at.Add(wait)) != 0 {
		t.Fatal("bucket wait", wait)
	}
	if d := l.peekDelay(at.Add(wait), 1); d != time.Second-wait {
		t.Fatal("rolling window", d)
	}
}
