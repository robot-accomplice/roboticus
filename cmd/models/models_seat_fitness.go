package models

import (
	"fmt"
	"os"

	"roboticus/cmd/internal/cmdutil"
)

func printSeatFitnessRows(rows []comparisonRow) {
	var bestCommModel, bestSpecModel string
	var bestCommScore, bestSpecScore float64
	var bestCommObs, bestCommTot int
	var bestSpecObs, bestSpecTot int

	for _, row := range rows {
		sf := row.SeatFitness
		if sf.CommunicatorObserved > 0 && sf.CommunicatorScore > bestCommScore {
			bestCommScore = sf.CommunicatorScore
			bestCommModel = row.Model
			bestCommObs = sf.CommunicatorObserved
			bestCommTot = sf.CommunicatorTotal
		}
		if sf.SpecialistObserved > 0 && sf.SpecialistScore > bestSpecScore {
			bestSpecScore = sf.SpecialistScore
			bestSpecModel = row.Model
			bestSpecObs = sf.SpecialistObserved
			bestSpecTot = sf.SpecialistTotal
		}
	}

	var seatRows [][]string
	if bestCommModel != "" {
		seatRows = append(seatRows, []string{
			"Communicator (CONV, MEMRC, DELEG)",
			bestCommModel,
			fmt.Sprintf("%.0f%% (%d/%d)", bestCommScore*100, bestCommObs, bestCommTot),
		})
	}
	if bestSpecModel != "" {
		seatRows = append(seatRows, []string{
			"Specialist (CODE, EXEC)",
			bestSpecModel,
			fmt.Sprintf("%.0f%% (%d/%d)", bestSpecScore*100, bestSpecObs, bestSpecTot),
		})
	}
	if len(seatRows) == 0 {
		return
	}
	_ = printBenchmarkSectionTitle(os.Stdout, "Role-weighted seat fitness")
	cmdutil.OutputTable([]string{"Seat", "Model", "Fitness"}, seatRows)
}
