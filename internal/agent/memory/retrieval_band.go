package memory

import "context"

// RetrievalBandKey is the trace annotation that records the whole memory band of a turn: every
// item retrieval injected, with its tier, row, score and cost. It is the per-turn record that the
// dreaming plan's learning curve is measured from (docs/design/dreaming-plan.md, phase 0).
const RetrievalBandKey = "retrieval.band"

// bandPreviewChars bounds the text kept for each item. The row id is the identity; the preview
// is only for a person who reads the trace.
const bandPreviewChars = 120

// RetrievalBand is the memory a turn received.
type RetrievalBand struct {
	Mode   string              `json:"mode"`
	Budget int                 `json:"budget_tokens"`
	Tokens int                 `json:"tokens"` // the rendered block
	Items  []RetrievalBandItem `json:"items"`
}

// RetrievalBandItem is one injected item. Working state and ambient notes are not rows of a
// searched tier, so each is one item with an empty ID.
type RetrievalBandItem struct {
	Tier  string  `json:"tier"`
	Table string  `json:"table,omitempty"`
	ID    string  `json:"id,omitempty"`
	Score float64 `json:"score"`
	// Via is the retrieval leg that found the row (fts, hybrid, keyword). The rendered row no longer
	// shows it (F7), so the trace is where it is kept.
	Via     string `json:"via,omitempty"`
	Tokens  int    `json:"tokens"`
	Preview string `json:"preview"`
	// text is the whole item, for in-process readers of the band (the recall evaluation scores
	// precision from it). It is not serialized: a turn trace keeps the preview only.
	text string
}

// annotateRetrievalBand records the band on the turn's trace, when the context carries one.
func (mr *Retriever) annotateRetrievalBand(ctx context.Context, mode string, budget int, rendered string, evidence []Evidence, working, ambient string) {
	tracer := retrievalTracerFromContext(ctx)
	if tracer == nil {
		return
	}
	band := RetrievalBand{Mode: mode, Budget: budget, Tokens: mr.tokensOf(rendered)}
	add := func(tier, table, id, via string, score float64, text string) {
		if text == "" {
			return
		}
		band.Items = append(band.Items, RetrievalBandItem{
			Tier: tier, Table: table, ID: id, Score: score, Via: via,
			Tokens: mr.tokensOf(text), Preview: safeUTF8Truncate(text, bandPreviewChars), text: text,
		})
	}
	add("working", "", "", "", 0, working)
	add("ambient", "", "", "", 0, ambient)
	for _, e := range evidence {
		add(e.SourceTier.String(), e.SourceTable, e.SourceID, e.RetrievalMode, e.Score, e.Content)
	}
	tracer.Annotate(RetrievalBandKey, band)
}

func (mr *Retriever) tokensOf(text string) int {
	cpt := max(mr.charsPerToken, 1)
	return (len(text) + cpt - 1) / cpt
}
