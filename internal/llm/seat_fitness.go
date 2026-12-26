package llm

import "strings"

// ModelSeat names an operational role a model can fill in Kopos (KOP-172).
// A flat seven-intent average conflates unrelated seats: a strong local
// communicator (CONVERSATION, MEMORY_RECALL, DELEGATION) should not be buried
// by a weak CODING score, and a specialist delegate should be judged on
// CODING and EXECUTION.
type ModelSeat string

const (
	SeatCommunicator ModelSeat = "communicator"
	SeatSpecialist   ModelSeat = "specialist"
)

var (
	communicatorSeatIntents = []IntentClass{IntentConversation, IntentMemoryRecall, IntentDelegation}
	specialistSeatIntents   = []IntentClass{IntentCoding, IntentExecution}
)

// SeatIntents returns the canonical intent classes that define a seat.
func SeatIntents(seat ModelSeat) []IntentClass {
	switch seat {
	case SeatCommunicator:
		out := make([]IntentClass, len(communicatorSeatIntents))
		copy(out, communicatorSeatIntents)
		return out
	case SeatSpecialist:
		out := make([]IntentClass, len(specialistSeatIntents))
		copy(out, specialistSeatIntents)
		return out
	default:
		return nil
	}
}

// SeatFitness reports role-weighted quality scores derived from per-intent
// benchmark evidence. Missing intents are excluded from the denominator and
// surfaced via Observed/Total so partial coverage is never disguised as zero.
type SeatFitness struct {
	CommunicatorScore    float64
	CommunicatorObserved int
	CommunicatorTotal    int
	SpecialistScore      float64
	SpecialistObserved   int
	SpecialistTotal      int
}

// ComputeSeatFitness computes communicator and specialist fitness from a
// per-intent quality map (keys matched case-insensitively against IntentClass.String()).
func ComputeSeatFitness(intentScores map[string]float64) SeatFitness {
	normalized := make(map[string]float64, len(intentScores))
	for k, v := range intentScores {
		key := strings.ToUpper(strings.TrimSpace(k))
		if key != "" {
			normalized[key] = v
		}
	}
	commScore, commObs := averageSeatIntents(normalized, communicatorSeatIntents)
	specScore, specObs := averageSeatIntents(normalized, specialistSeatIntents)
	return SeatFitness{
		CommunicatorScore:    commScore,
		CommunicatorObserved: commObs,
		CommunicatorTotal:    len(communicatorSeatIntents),
		SpecialistScore:      specScore,
		SpecialistObserved:   specObs,
		SpecialistTotal:      len(specialistSeatIntents),
	}
}

func averageSeatIntents(scores map[string]float64, intents []IntentClass) (float64, int) {
	var sum float64
	var observed int
	for _, ic := range intents {
		if q, ok := scores[ic.String()]; ok {
			sum += q
			observed++
		}
	}
	if observed == 0 {
		return 0, 0
	}
	return sum / float64(observed), observed
}
