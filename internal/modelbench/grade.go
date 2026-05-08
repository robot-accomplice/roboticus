package modelbench

import "math"

const (
	QualitativeGradeUnrated = "unrated"

	QualitativeGradeA      = "A"
	QualitativeGradeAMinus = "A-"
	QualitativeGradeB      = "B"
	QualitativeGradeBMinus = "B-"
	QualitativeGradeC      = "C"
	QualitativeGradeCMinus = "C-"
	QualitativeGradeD      = "D"
	QualitativeGradeDMinus = "D-"
	QualitativeGradeF      = "F"

	qualitativeGradeAPercentFloor      = 90.0
	qualitativeGradeBPercentFloor      = 80.0
	qualitativeGradeCPercentFloor      = 70.0
	qualitativeGradeDPercentFloor      = 60.0
	qualitativeGradeMinusBandRemainder = 5.0
	qualitativeGradeRoundingFactor     = 100.0
	percentScale                       = 100.0
)

// QualitativeGradeFromFraction maps a 0.0-1.0 quality score to the shared
// A/B/C/D/F benchmark/soak grade vocabulary.
func QualitativeGradeFromFraction(score float64) string {
	return QualitativeGradeFromPercent(score * percentScale)
}

// QualitativeGradeFromPercent maps a percentage quality score to the shared
// A/B/C/D/F benchmark/soak grade vocabulary. Minus suffixes indicate the lower
// half of a passing grade band.
func QualitativeGradeFromPercent(score float64) string {
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return QualitativeGradeUnrated
	}
	score = math.Round(score*qualitativeGradeRoundingFactor) / qualitativeGradeRoundingFactor
	switch {
	case score < qualitativeGradeDPercentFloor:
		return QualitativeGradeF
	case score >= qualitativeGradeAPercentFloor:
		if gradeBandOffset(score, qualitativeGradeAPercentFloor) < qualitativeGradeMinusBandRemainder {
			return QualitativeGradeAMinus
		}
		return QualitativeGradeA
	case score >= qualitativeGradeBPercentFloor:
		if gradeBandOffset(score, qualitativeGradeBPercentFloor) < qualitativeGradeMinusBandRemainder {
			return QualitativeGradeBMinus
		}
		return QualitativeGradeB
	case score >= qualitativeGradeCPercentFloor:
		if gradeBandOffset(score, qualitativeGradeCPercentFloor) < qualitativeGradeMinusBandRemainder {
			return QualitativeGradeCMinus
		}
		return QualitativeGradeC
	default:
		if gradeBandOffset(score, qualitativeGradeDPercentFloor) < qualitativeGradeMinusBandRemainder {
			return QualitativeGradeDMinus
		}
		return QualitativeGradeD
	}
}

func gradeBandOffset(score, floor float64) float64 {
	return math.Max(0.0, score-floor)
}
