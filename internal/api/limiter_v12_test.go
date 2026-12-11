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
