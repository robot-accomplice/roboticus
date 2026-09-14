package skills

import (
	"embed"
	"path"
	"sort"

	"github.com/rs/zerolog/log"
)

// builtinSkillFS holds the framework's shipped skills. Unlike the per-instance skills directory
// (user/operator content), these are compiled into the binary so EVERY instance has them without any
// setup or seeding step. Add a general, PII-free competency skill here; keep personal/task skills in
// the instance skills directory instead.
//
//go:embed builtin/*.md
var builtinSkillFS embed.FS

// LoadBuiltin parses every embedded builtin skill. It reuses the same instruction parser as the file
// loader, so builtin and user skills obey identical frontmatter, trigger, and body rules. A malformed
// builtin is logged and skipped rather than aborting the set (it can never happen for a shipped file
// that passed tests, but the loader stays defensive). Results are name-sorted for deterministic order.
func LoadBuiltin() []*Skill {
	entries, err := builtinSkillFS.ReadDir("builtin")
	if err != nil {
		log.Warn().Err(err).Msg("skills: failed to read embedded builtin directory")
		return nil
	}
	var out []*Skill
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".md" {
			continue
		}
		data, err := builtinSkillFS.ReadFile(path.Join("builtin", e.Name()))
		if err != nil {
			log.Warn().Err(err).Str("file", e.Name()).Msg("skills: failed to read embedded builtin skill")
			continue
		}
		skill, err := parseInstruction(data, "builtin:"+e.Name())
		if err != nil {
			log.Warn().Err(err).Str("file", e.Name()).Msg("skills: failed to parse embedded builtin skill")
			continue
		}
		out = append(out, skill)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}
