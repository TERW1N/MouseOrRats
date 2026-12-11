package world

import "strings"

// Teleport counts a firing even when it causes no HP loss.
type DamageEvents struct {
	Ball     int `json:"ball"`
	Hatch    int `json:"hatch"`
	Teleport int `json:"teleport"`
	Enemy    int `json:"enemy"`
}

type LossEvents struct {
	Ball   int `json:"ball"`
	Hatch  int `json:"hatch"`
	Enemy  int `json:"enemy"`
	Spawn  int `json:"spawn"`
	Recall int `json:"recall"`
}

// ApplyLogs deduplicates the rolling log before attributing individual events.
// The server can emit a hit, a cause of death and a generic "died at" line.
func (t *Tracker) countLogEvent(msg string) {
	damage, loss := &t.DamageEvents, &t.LossEvents
	fatal := strings.Contains(msg, "died") || strings.Contains(msg, "killed") ||
		strings.Contains(msg, "eliminated") || strings.Contains(msg, "crushed") ||
		strings.Contains(msg, "(hp 0/") || strings.Contains(msg, "(hp 0)")
	switch {
	case strings.Contains(msg, "rolling ball"):
		if strings.Contains(msg, "damage") || strings.Contains(msg, "hit by") {
			damage.Ball++
		}
		if fatal {
			loss.Ball++
		}
	case strings.Contains(msg, "hatch"):
		if strings.Contains(msg, "fell into") || strings.Contains(msg, "took damage") {
			damage.Hatch++
		}
		if fatal {
			loss.Hatch++
		}
	case strings.Contains(msg, "teleported"):
		damage.Teleport++
	case strings.Contains(msg, "was hit in the "):
		damage.Enemy++
	case strings.Contains(msg, "killed by a hit") || strings.Contains(msg, "killed by an enemy"):
		loss.Enemy++
	case strings.Contains(msg, "died from overstaying in the spawn"), strings.Contains(msg, "died in spawn"):
		loss.Spawn++
	case strings.Contains(msg, "recalled"):
		loss.Recall++
	}
}
