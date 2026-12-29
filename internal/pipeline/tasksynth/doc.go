// Package tasksynth holds task synthesis: the intent, complexity, planned action
// and retrieval decision for a turn, and the retrieval strategy that follows from
// them. It imports classify, turntext and artifacts only, so the turn policy can
// import it. The action gate (MapPlannedAction) stays in package pipeline, because
// it reads the decomposition result (KOP-441).
package tasksynth
