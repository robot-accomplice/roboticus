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

// SplitGrade splits a letter grade into its base letter and modifier cells.
// For A/A-/B/B-/C/C-/D/D-/F (and a future B+) the letter is the leading rune
// and the modifier is "", "-", or "+". For "unrated" or any non-letter value
// the whole input is returned as the letter with an empty modifier.
func SplitGrade(grade string) (letter, modifier string) {
	runes := []rune(grade)
	if len(runes) == 2 && (runes[1] == '-' || runes[1] == '+') {
		return string(runes[0]), string(runes[1])
	}
	if len(runes) == 1 {
		return grade, ""
	}
	return grade, ""
}

// FormatGradeAligned renders a grade as a fixed two-cell string: the base
// letter in column 0 and the +/- modifier (or a padding space) in column 1.
// This keeps letters aligned across rows regardless of modifier, e.g.
// "A"->"A ", "C-"->"C-", "B+"->"B+", "F"->"F ". Multi-rune edge labels such
// as "unrated" are returned as-is so they do not crash alignment.
func FormatGradeAligned(grade string) string {
	letter, modifier := SplitGrade(grade)
	if len([]rune(letter)) != 1 {
		return grade
	}
	if modifier == "" {
		modifier = " "
	}
	return letter + modifier
}
