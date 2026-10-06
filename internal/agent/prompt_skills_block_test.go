package agent

import (
	"fmt"
	"strings"
	"testing"
)

// TestActiveSkillsBlock_SpendsItsBytesOnNamesNotOrdinals pins the shape of the skills block.
//
// It rendered "### Skill N\n{name}\n\n" per skill, which inverts the useful part: the H3 title is an
// ordinal that identifies nothing, and the skill's actual name is demoted into the body. Measured
// on the recorded prompt for turn 3c28a7a0 (system_prompt_assembled, 42 sections): 32 skills whose
// bodies totalled 588 chars carried 471 chars of "### Skill N" scaffolding - 44% of the block spent
// on headers that name nothing.
//
// The ordinal is not merely wasteful, it is unusable: nothing else in the prompt, the tools, or the
// model's vocabulary refers to a skill as "Skill 17", so the number cannot be cited, matched or
// acted on. A list of names costs less and says more.
//
// This is a size AND a clarity property, so it asserts both: the names must be present, and the
// block must not reintroduce per-skill ordinal headers.
func TestActiveSkillsBlock_SpendsItsBytesOnNamesNotOrdinals(t *testing.T) {
	names := make([]string, 0, 32)
	for i := range 32 {
		names = append(names, fmt.Sprintf("skill-name-%02d", i))
	}
	prompt := BuildSystemPrompt(PromptConfig{AgentName: "Bot", Skills: names})

	if !strings.Contains(prompt, "## Active Skills") {
		t.Fatal("the Active Skills section disappeared")
	}
	for _, n := range names {
		if !strings.Contains(prompt, n) {
			t.Errorf("skill %q is not named in the prompt; the block exists to say which skills are active", n)
		}
	}
	if strings.Contains(prompt, "### Skill 1") {
		t.Error("per-skill ordinal headers are back: '### Skill N' titles nothing, cannot be cited, " +
			"and cost more than the name it displaces")
	}

	// The block must be dominated by content, not scaffolding.
	start := strings.Index(prompt, "## Active Skills")
	block := prompt[start:]
	if end := strings.Index(block[1:], "\n## "); end >= 0 {
		block = block[:end+1]
	}
	content := 0
	for _, n := range names {
		content += len(n)
	}
	if overhead := len(block) - content; overhead > content {
		t.Errorf("skills block is %d bytes for %d bytes of names (%d overhead): scaffolding exceeds content",
			len(block), content, overhead)
	}
}

// A description, when one exists, rides on the same line as the name rather than earning the skill
// its own subsection. SkillDescriptions is currently populated by nothing in production, so this
// pins the intended shape for when it is.
func TestActiveSkillsBlock_DescriptionRidesWithTheName(t *testing.T) {
	prompt := BuildSystemPrompt(PromptConfig{
		AgentName:         "Bot",
		Skills:            []string{"alpha"},
		SkillDescriptions: map[string]string{"alpha": "does the alpha thing"},
	})
	if !strings.Contains(prompt, "alpha: does the alpha thing") {
		t.Errorf("want the description on the name's line; got:\n%s", prompt)
	}
}
