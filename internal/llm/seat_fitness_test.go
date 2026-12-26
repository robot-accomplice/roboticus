package llm

import (
	"math"
	"testing"
)

func TestComputeSeatFitness_SeparatesCommunicatorFromSpecialist(t *testing.T) {
	// KOP-172 motivating profile: strong communicator (CONV 96%, MEMRC 91%, DELEG 88%)
	// with weak coding/execution (CODING 20%, EXEC 50%).
	fit := ComputeSeatFitness(map[string]float64{
		"CONVERSATION":  0.96,
		"MEMORY_RECALL": 0.91,
		"DELEGATION":    0.88,
		"CODING":        0.20,
		"EXECUTION":     0.50,
	})

	if fit.CommunicatorObserved != 3 || fit.CommunicatorTotal != 3 {
		t.Fatalf("CommunicatorObserved = %d/%d, want 3/3", fit.CommunicatorObserved, fit.CommunicatorTotal)
	}
	wantComm := (0.96 + 0.91 + 0.88) / 3.0
	if math.Abs(fit.CommunicatorScore-wantComm) > 1e-9 {
		t.Fatalf("CommunicatorScore = %.4f, want %.4f", fit.CommunicatorScore, wantComm)
	}

	if fit.SpecialistObserved != 2 || fit.SpecialistTotal != 2 {
		t.Fatalf("SpecialistObserved = %d/%d, want 2/2", fit.SpecialistObserved, fit.SpecialistTotal)
	}
	wantSpec := (0.20 + 0.50) / 2.0
	if math.Abs(fit.SpecialistScore-wantSpec) > 1e-9 {
		t.Fatalf("SpecialistScore = %.4f, want %.4f", fit.SpecialistScore, wantSpec)
	}
}

func TestComputeSeatFitness_HandlesPartialAndEmptyEvidence(t *testing.T) {
	partial := ComputeSeatFitness(map[string]float64{
		"conversation": 0.90,
	})
	if partial.CommunicatorObserved != 1 || math.Abs(partial.CommunicatorScore-0.90) > 1e-9 {
		t.Fatalf("partial communicator = %.2f (%d/%d), want 0.90 (1/3)",
			partial.CommunicatorScore, partial.CommunicatorObserved, partial.CommunicatorTotal)
	}
	if partial.SpecialistObserved != 0 || partial.SpecialistScore != 0 {
		t.Fatalf("partial specialist = %.2f (%d/%d), want 0 (0/2)",
			partial.SpecialistScore, partial.SpecialistObserved, partial.SpecialistTotal)
	}

	empty := ComputeSeatFitness(nil)
	if empty.CommunicatorObserved != 0 || empty.SpecialistObserved != 0 {
		t.Fatalf("empty evidence must report 0 observed, got %+v", empty)
	}
}
