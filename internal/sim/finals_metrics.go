package sim

// FinalsMetrics separates where enemy kills occurred from the coins physically
// dropped into bags. Gross drops can include the same coin multiple times:
// recovery by either side is deliberately not subtracted.
type FinalsMetrics struct {
	EnemyDeathsEdge, EnemyDeathsMiddle, EnemyDeathsCenter                 int
	GrossCoinsDroppedBall, GrossCoinsDroppedHatch, GrossCoinsDroppedEnemy int
}

// Add accumulates one team's counters across independent rounds.
func (s *FinalsMetrics) Add(v FinalsMetrics) {
	s.EnemyDeathsEdge += v.EnemyDeathsEdge
	s.EnemyDeathsMiddle += v.EnemyDeathsMiddle
	s.EnemyDeathsCenter += v.EnemyDeathsCenter
	s.GrossCoinsDroppedBall += v.GrossCoinsDroppedBall
	s.GrossCoinsDroppedHatch += v.GrossCoinsDroppedHatch
	s.GrossCoinsDroppedEnemy += v.GrossCoinsDroppedEnemy
}

func (s *FinalsMetrics) recordDeath(a *arena, p point, cause string, coins int) {
	switch cause {
	case "ball":
		s.GrossCoinsDroppedBall += coins
	case "hatch":
		s.GrossCoinsDroppedHatch += coins
	case "enemy":
		s.GrossCoinsDroppedEnemy += coins
		r2, rim := sq(p.Sub(a.center)), max(0, a.radius-100)
		switch {
		case r2 <= 35*35: // Center wins an overlap on small smoke-test boards.
			s.EnemyDeathsCenter++
		case r2 >= rim*rim:
			s.EnemyDeathsEdge++
		default:
			s.EnemyDeathsMiddle++
		}
	}
}
