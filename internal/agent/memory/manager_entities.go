// manager_entities.go — entity extraction for relationship memory ingestion.

package memory

import "strings"

const maxEntitiesPerMessage = 5

// extractEntities returns the @mentions in text. An @mention is a lexical
// marker the author typed to name an entity, so it needs no classification.
//
// Free text is not mined for names. A capitalisation heuristic with stop-word
// lists stored "I'm", "Send", "Which" and "CC'ed" as trusted contacts on loyd.
// Names in prose need a structural source (known identities, message
// participants) or a model, not a vocabulary.
func extractEntities(text string) []string {
	var entities []string
	seen := make(map[string]bool)
	for _, w := range strings.Fields(text) {
		if !strings.HasPrefix(w, "@") {
			continue
		}
		name := strings.Trim(w[1:], ".,!?;:")
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		entities = append(entities, name)
		seen[key] = true
		if len(entities) >= maxEntitiesPerMessage {
			break
		}
	}
	return entities
}
