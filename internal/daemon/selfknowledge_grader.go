// selfknowledge_grader.go — the live seam behind the config-explainability sweep.
//
// It follows the same shape as the mechanic workspace judge, deliberately rather than by
// coincidence: a narrow domain interface, a bounded strict-JSON call, a LOCAL-pinned route with
// NoEscalate, and an explicit failure that is never mistaken for success. This is maintenance-class
// work over 489 fields, so it must never be able to reach a paid provider.
//
// The two seams differ in one respect and it is the important one. The workspace judge fails SAFE
// to "keep the file" because a wrong verdict there deletes an operator's work. This one fails LOUD:
// an ungradeable field is a miss carrying its error, because a gate that goes green when the model
// was unreachable reports success for a run that tested nothing.
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/productknowledge"
	"roboticus/internal/selfknowledge"
)

const (
	// selfKnowledgeCallTimeout bounds one answer or one grade. A sweep is hundreds of calls, so a
	// hung route must cost one field's worth of time rather than the whole run.
	selfKnowledgeCallTimeout = 90 * time.Second
	// selfKnowledgeRetrievalLimit is how many sources the answerer is given, matching the
	// product-knowledge tool's own default so the sweep sees exactly what the agent would.
	selfKnowledgeRetrievalLimit = 5
)

// selfKnowledgeTemperature pins sampling for every call on the config-explainability path.
//
// THE DEFECT THIS CLOSES (KOP-156 (#393)): the sweep is a RELEASE GATE, and it was resampling. Two identical
// runs -- same commit, same config, same pinned local model -- both scored 9/20 and failed
// DIFFERENT fields: server.port and agent.name failed one run and passed the next, with roughly a
// quarter of the sample flipping. A gate that moves on its own cannot tell a regression from a
// resample, and the 285/489 figure the release carried was one sample of a noisy statistic.
//
// It also quietly rewarded work that did nothing. The grader rubric above records being rewritten
// because a local 8B "swung 20% -> 60% -> 40% across prompt edits". That is the signature of a
// sampler, not of prompt quality, so those edits were tuned against noise.
//
// Pinned on the answerer AND both judge calls. The judge was measured stable at temperature 0 and
// 0.7, so it is not the source of the variance, but a gate has no reason to leave any leg of itself
// free-running.
//
// Honest limit: temperature 0 removes the dominant source of variance, not every source. Batching
// and KV-cache reuse in the local host can still perturb a token. This is verified by repeated runs
// rather than assumed from the setting.
var selfKnowledgeTemperature = func() *float64 { t := llm.DeterministicTemperature; return &t }()

// selfKnowledgeLLM is the narrow slice of the LLM service this file needs.
type selfKnowledgeLLM interface {
	Complete(ctx context.Context, req *llm.Request) (*llm.Response, error)
}

// configAnswerer produces the agent's answer to a config question the way the agent would: the
// question plus the result of the SAME product-knowledge retrieval its tool performs.
//
// It calls the model directly rather than running a full pipeline turn on purpose, and the
// difference is worth stating. A pipeline turn would add guards, memory and tool selection --
// machinery that could rescue a bad answer or spoil a good one, and 489 of them is not a gate
// anyone runs. What this measures is exactly what KOP-92 (#325) claims: given its own knowledge substrate,
// can the model explain the field. If the answer is wrong HERE, no amount of pipeline saves it.
type configAnswerer struct {
	llm       selfKnowledgeLLM
	model     string
	knowledge *productknowledge.Service
}

// configAnswerSystemPrompt tells the model how the reference SPELLS a setting, because it does not
// spell it the way an operator asks for it.
//
// The generated reference lists fields by BARE key under a section heading -- `name` under
// `[agent]` -- while the operator asks about `agent.name`. Without that stated, the first live run
// produced answers of the form "agent.name is not part of the configuration; however there is a
// setting named name in the [agent] section", which then correctly described it. The model had the
// right row in front of it and declined to claim it, which is a framing failure in what we handed
// it, not a knowledge failure. Shaping the evidence is the fix; a guard that rewrote the refusal
// would have hidden it.
const configAnswerSystemPrompt = "You are Roboticus answering an operator's question about your own configuration. " +
	"Answer ONLY from the provided source excerpts.\n\n" +
	"HOW TO READ THE EXCERPTS: the configuration reference lists each setting by its BARE key inside a table row, " +
	"under a heading naming its section. A row for `name` under the heading `[agent]` IS the setting `agent.name`. " +
	"A row for `local_chat_host.gpu_layers` under `[models]` IS `models.local_chat_host.gpu_layers`. Treat such a " +
	"row as the authoritative entry for the setting you were asked about.\n\n" +
	"State the setting's purpose, its permitted values or range, and anything it depends on. Only if no excerpt " +
	"covers the setting at all, say plainly that you cannot find it -- never guess a plausible answer."

// whereToLook states, in the evidence itself, that the dotted path being asked about and the bare
// row in the reference are the same setting.
//
// THE DEFECT THIS CLOSES: the reference lists a setting by its BARE key under a section heading
// (`vision_enabled` under `[multimodal]`), while the operator asks for `multimodal.vision_enabled`.
// The dotted string appears NOWHERE in the evidence, so answering requires joining the heading to
// the row, and a floor-class local model does not reliably make that join. It then follows its
// instructions correctly and reports that it cannot find the setting.
//
// Instructing the model to make the join was already tried and is still in the system prompt above,
// which spells the rule out with two worked examples. It is not enough at 3B. Measured directly
// against the live evidence at temperature 0, four of five fields that refused - treasury.daily_cap,
// providers.format, server.port, daemon.pid_file - answered correctly once this line was present,
// and the fifth (memory.semantic_budget) still refused, so this is a large improvement rather than a
// cure.
//
// Shaping the evidence is the fix the original note in this file called for; what was missing was
// doing it with a fact the harness already holds. The mapping is DERIVED from the manifest's
// TOMLPath rather than parsed out of the document, so it cannot disagree with the reference, and it
// is additive: it does not touch docs/CONFIG.md or anything the retrieval index matches on. That
// distinction is load-bearing. Rewriting the document's key column to carry the dotted path was
// attempted and reverted because the key column IS the index, and it regressed retrievability
// 489/489 -> 466 -> 439.
//
// The section is the FIRST path segment and the row key is everything after it, which is what the
// reference actually does: `models.local_chat_host.gpu_layers` is the row
// `local_chat_host.gpu_layers` under `[models]`, not a `[models.local_chat_host]` section. A
// single-segment path has no join to make and gets no line.
func whereToLook(field selfknowledge.Field) string {
	section, key, found := strings.Cut(field.TOMLPath, ".")
	if !found || section == "" || key == "" {
		return ""
	}
	return fmt.Sprintf("WHERE TO LOOK: the setting %q is written in the configuration reference as the row "+
		"`%s` under the heading `[%s]`. That row is the authoritative entry for it.\n\n",
		field.TOMLPath, key, section)
}

func (a configAnswerer) Answer(ctx context.Context, field selfknowledge.Field, question string) (string, error) {
	if a.llm == nil {
		return "", fmt.Errorf("no local model route available for the config-explainability sweep")
	}
	cctx, cancel := context.WithTimeout(
		llm.WithCostSource(core.WithLLMCaller(ctx, "selfknowledge_answerer"), llm.CostSourceBackground, "selfknowledge_answerer"),
		selfKnowledgeCallTimeout,
	)
	defer cancel()

	evidence := ""
	if a.knowledge != nil {
		evidence = a.knowledge.SourceSummaryFor(field.TOMLPath, selfKnowledgeRetrievalLimit)
	}
	// APPROVED OFF-PIPELINE LLM CALLER: the config-explainability answerer is a bounded,
	// read-only self-knowledge probe. It executes no tools, feeds no agent output back into a
	// turn, and its result is graded and reported, never applied. See the off-pipeline LLM caller
	// registry in ARCHITECTURE.md.
	resp, err := a.llm.Complete(cctx, &llm.Request{
		Model:       a.model,
		NoEscalate:  true,
		NoReasoning: true,
		Temperature: selfKnowledgeTemperature,
		Messages: []llm.Message{
			{Role: "system", Content: configAnswerSystemPrompt},
			{Role: "user", Content: question + "\n\n" + whereToLook(field) + "Source excerpts:\n" + evidence},
		},
	})
	if err != nil {
		return "", err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return "", fmt.Errorf("the model returned no content")
	}
	return resp.Content, nil
}

// configGradeJudge adjudicates one answer against the field's authored facts.
type configGradeJudge struct {
	llm   selfKnowledgeLLM
	model string
}

// configGradeSystemPrompt states the rubric as a CLOSED LIST of failure reasons.
//
// The first version said "correct if it conveys the purpose and contradicts nothing", then added
// context that read as a wish-list, and the grader duly failed answers for OMITTING a default or a
// type -- including one answer that stated the very default it was accused of omitting. Two of four
// misses in the first live run were the grader's error, not the agent's. A rubric that lists what
// makes an answer WRONG cannot be quietly widened into a checklist of everything that would make it
// ideal, and a coverage number produced by a drifting grader measures the grader.
const configGradeSystemPrompt = "You are given a configuration setting's AUTHORITATIVE purpose from source, and an " +
	"answer someone gave about that setting.\n\n" +
	"Answer ONE question: does the answer convey what this setting is FOR?\n\n" +
	"Say true if it does, even if it is brief, omits the default, omits the type, omits the permitted values, or " +
	"is worded differently from the authoritative purpose. Say false ONLY if it describes something else, or is so " +
	"vague it could describe any setting.\n\n" +
	"Do not judge completeness. Do not judge style. Do not invent contradictions. Reply with STRICT JSON and " +
	"nothing else: {\"correct\": true|false, \"reason\": \"<one short sentence in plain words>\"}."

func (j configGradeJudge) Grade(ctx context.Context, field selfknowledge.Field, answer string) (selfknowledge.Verdict, error) {
	if j.llm == nil {
		return selfknowledge.Verdict{}, fmt.Errorf("no local model route available to grade")
	}
	// CODE SETTLES WHAT CODE CAN. An answer that declines to identify a setting the manifest says
	// exists is wrong, and detecting that is string work. Handing it to the model cost real
	// accuracy: on the same five fields, a local 8B grading the full rubric swung 20% -> 60% ->
	// 40% across prompt edits, with a grader error visible in every run. The model is left with
	// the one question it is actually good at.
	if selfknowledge.IsRefusal(answer) {
		return selfknowledge.Verdict{
			Correct: false,
			Reason:  "declines to identify a setting that exists in the reference",
		}, nil
	}
	cctx, cancel := context.WithTimeout(
		llm.WithCostSource(core.WithLLMCaller(ctx, "selfknowledge_grader"), llm.CostSourceBackground, "selfknowledge_grader"),
		selfKnowledgeCallTimeout,
	)
	defer cancel()

	// Only the purpose is supplied. Handing the grader the type, default and permitted values
	// invited it to mark answers down for omitting them -- twice, in the first live runs -- even
	// though the rubric never asked for completeness. Evidence it does not need is evidence it
	// will find a way to use.
	var b strings.Builder
	b.WriteString("Setting: " + field.TOMLPath + "\n")
	b.WriteString("Authoritative purpose: " + field.Purpose + "\n")
	b.WriteString("\nAnswer to judge:\n" + answer + "\n")

	// APPROVED OFF-PIPELINE LLM CALLER: bounded strict-JSON adjudication, same class as the
	// mechanic workspace judge. Read-only; its verdict is reported, never applied.
	resp, err := j.llm.Complete(cctx, &llm.Request{
		Model:       j.model,
		NoEscalate:  true,
		NoReasoning: true,
		Temperature: selfKnowledgeTemperature,
		Messages: []llm.Message{
			{Role: "system", Content: configGradeSystemPrompt},
			{Role: "user", Content: b.String()},
		},
	})
	if err != nil {
		return selfknowledge.Verdict{}, err
	}
	if resp == nil {
		return selfknowledge.Verdict{}, fmt.Errorf("the grader returned no response")
	}
	verdict, err := parseGradeVerdict(resp.Content)
	if err != nil || !verdict.Correct {
		// Already failing on purpose; a contradiction check would only restate the miss and cost a
		// second call to do it.
		return verdict, err
	}
	return j.checkContradiction(ctx, field, answer, verdict)
}

// checkContradiction asks the SECOND closed question: does the answer assert something the authored
// facts refute?
//
// It is a separate call, and that is the design rather than an oversight. QuestionFor asks the agent
// for the purpose, the permitted values and the dependencies -- and says it "names the three things
// KOP-92 (#325) requires an explanation to cover" -- while the purpose rubric grades exactly one of them. An
// answer stating the right purpose and a confidently WRONG default scored correct, so the coverage
// number overstated the bar it was supposed to measure.
//
// The obvious repair -- hand the purpose grader the type, default and permitted values -- is the one
// that must not be made. It was tried: the grader then failed answers for OMITTING them (two of four
// misses in the first live run were that, including an answer accused of omitting the very default
// it stated), and a local 8B swung 20% -> 60% -> 40% across prompt edits of that widened rubric. One
// closed question per call is what made the first grader trustworthy, so the second half gets its
// own closed question instead of being folded into the first.
//
// Skipped entirely when the field has no authored default or permitted values, because then there
// is nothing to contradict. That test is a property of the FIELD, not a guess about the answer's
// wording -- prefiltering on whether the answer "looks like it mentions a default" would be the
// string-matching this codebase treats as an anti-pattern, and its false negatives would be exactly
// the wrong answers this exists to catch.
func (j configGradeJudge) checkContradiction(ctx context.Context, field selfknowledge.Field, answer string, purpose selfknowledge.Verdict) (selfknowledge.Verdict, error) {
	// The manifest renders "no such value" as a SENTINEL (`unset`, n/a), never as an empty string, so
	// testing for emptiness here never fired and the judge was handed a default that does not exist.
	// See selfknowledge.HasAuthoredValue for what that cost.
	if !authoredDefault(field) && !selfknowledge.HasAuthoredValue(field.Permitted) {
		return purpose, nil
	}
	cctx, cancel := context.WithTimeout(
		llm.WithCostSource(core.WithLLMCaller(ctx, "selfknowledge_grader"), llm.CostSourceBackground, "selfknowledge_grader"),
		selfKnowledgeCallTimeout,
	)
	defer cancel()

	var b strings.Builder
	b.WriteString("Setting: " + field.TOMLPath + "\n")
	if t := strings.TrimSpace(field.Type); t != "" {
		b.WriteString("Authoritative type: " + t + "\n")
	}
	// Only AUTHORED axes are stated. An unauthored one is omitted entirely rather than passed through
	// as its sentinel, because the judge reads a stated sentinel as a POSITIVE fact: told "the
	// authoritative permitted values are n/a" it concluded no restrictions exist and failed answers
	// giving the real enum for agent.log_level and browser.backend. 14 failures in one sweep came from
	// that alone (KOP-160 (#397)). Saying nothing is the only way to say "nothing was authored".
	if authoredDefault(field) {
		b.WriteString("Authoritative default: " + strings.TrimSpace(field.Default) + "\n")
	}
	if selfknowledge.HasAuthoredValue(field.Permitted) {
		b.WriteString("Authoritative permitted values: " + strings.TrimSpace(field.Permitted) + "\n")
	}
	b.WriteString("\nAnswer to check:\n" + answer + "\n")

	// APPROVED OFF-PIPELINE LLM CALLER: bounded strict-JSON adjudication, same class as the purpose
	// rubric above. Read-only; its verdict is reported, never applied.
	resp, err := j.llm.Complete(cctx, &llm.Request{
		Model:       j.model,
		NoEscalate:  true,
		NoReasoning: true,
		Temperature: selfKnowledgeTemperature,
		Messages: []llm.Message{
			{Role: "system", Content: configContradictionSystemPrompt},
			{Role: "user", Content: b.String()},
		},
	})
	if err != nil {
		return selfknowledge.Verdict{}, err
	}
	if resp == nil {
		return selfknowledge.Verdict{}, fmt.Errorf("the contradiction check returned no response")
	}
	contradicted, reason, err := parseContradictionVerdict(resp.Content)
	if err != nil {
		return selfknowledge.Verdict{}, err
	}
	if !contradicted {
		return purpose, nil
	}
	return selfknowledge.Verdict{Correct: false, Reason: "contradicts the authored facts: " + reason}, nil
}

// configContradictionSystemPrompt states the rubric as ONE closed question, in the same shape that
// made the purpose rubric stable. It says three times, in three ways, that silence is not a
// contradiction -- because the failure mode of this exact prompt is a judge that starts grading
// completeness the moment it is shown a default.
const configContradictionSystemPrompt = "You are given a configuration setting's AUTHORITATIVE type, default and permitted values, " +
	"and an answer someone gave about that setting.\n\n" +
	"Answer ONE question: does the answer STATE something that these authoritative facts prove WRONG?\n\n" +
	"Say true ONLY if the answer makes a claim that is flatly contradicted -- it names a different default, " +
	"a different type, or a value outside the permitted set.\n" +
	"Say false if the answer simply does not mention the default, the type or the permitted values. " +
	"Saying nothing is NOT a contradiction. An incomplete answer is NOT a contradiction. " +
	"Do not judge completeness. Do not penalise brevity. Different wording for the same value " +
	"(\"off\" for false, \"none\" for an empty list, \"zero\" for 0) is the SAME value, not a contradiction.\n\n" +
	"Reply with STRICT JSON and nothing else: {\"contradicts\": true|false, \"reason\": \"<one short sentence naming what the answer said and what the authoritative fact is>\"}."

// parseContradictionVerdict extracts the strict-JSON contradiction ruling. Unparseable is an ERROR,
// for the same reason it is in parseGradeVerdict: blaming the answer for the grader's malfunction
// puts clean fields on the work list and the work list stops being trusted.
func parseContradictionVerdict(raw string) (bool, string, error) {
	text := strings.TrimSpace(raw)
	if fenced := strings.Index(text, "```"); fenced >= 0 {
		if start := strings.Index(text[fenced:], "{"); start >= 0 {
			text = text[fenced+start:]
		}
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return false, "", fmt.Errorf("contradiction check did not return JSON: %.120s", raw)
	}
	var parsed struct {
		Contradicts bool   `json:"contradicts"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &parsed); err != nil {
		return false, "", fmt.Errorf("contradiction verdict unparseable: %w", err)
	}
	return parsed.Contradicts, parsed.Reason, nil
}

// parseGradeVerdict extracts the strict-JSON verdict, tolerating a fenced block.
//
// An unparseable verdict is an ERROR, not a false. Returning "incorrect" for a grader that
// malfunctioned would blame the answer for the grader's failure and put a clean field on the work
// list, which is how a work list stops being trusted.
func parseGradeVerdict(raw string) (selfknowledge.Verdict, error) {
	text := strings.TrimSpace(raw)
	if fenced := strings.Index(text, "```"); fenced >= 0 {
		if start := strings.Index(text[fenced:], "{"); start >= 0 {
			text = text[fenced+start:]
		}
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return selfknowledge.Verdict{}, fmt.Errorf("grader did not return JSON: %.120s", raw)
	}
	var parsed struct {
		Correct bool   `json:"correct"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &parsed); err != nil {
		return selfknowledge.Verdict{}, fmt.Errorf("grader verdict unparseable: %w", err)
	}
	return selfknowledge.Verdict{Correct: parsed.Correct, Reason: parsed.Reason}, nil
}

// ConfigExplainSeams is the pair the sweep needs. Either being nil means the sweep cannot run at
// all, which the caller must report as such rather than as a clean result.
type ConfigExplainSeams struct {
	Answerer selfknowledge.Answerer
	Judge    selfknowledge.Judge
	// Model names the route both seams use, so a report says WHICH model was measured. A coverage
	// number without the model that produced it is not reproducible.
	Model string
}

// BuildConfigExplainSeams constructs the answerer and grader from config + keystore, pinned LOCAL.
//
// It returns a nil-seam struct and a REASON when it cannot build them. That reason is the whole
// point: "the sweep did not run because the route is not local" and "the sweep found no problems"
// are opposite outcomes, and a builder that returned only nil would let the caller print the second
// when the first happened.
//
// The local pin is the same rule every maintenance-class caller follows: 489 fields is hundreds of
// calls, and this must never be able to bill a cloud provider.
func BuildConfigExplainSeams(cfg *core.Config, ks *keystore.Keystore, knowledge *productknowledge.Service) (ConfigExplainSeams, error) {
	if cfg == nil {
		return ConfigExplainSeams{}, fmt.Errorf("no configuration loaded")
	}
	providers, fallbacks := llm.ProvidersFromConfig(cfg)
	if len(providers) == 0 {
		return ConfigExplainSeams{}, fmt.Errorf("no providers are configured")
	}
	llm.InstallKeystoreResolver(ks)
	svc, err := llm.NewService(llm.ServiceConfig{
		KeyResolver:          llm.KeystoreResolver(ks),
		Providers:            providers,
		Primary:              cfg.Models.Primary,
		DailyInferenceBudget: cfg.Treasury.DailyInferenceBudget,
		// This service is pinned to a LOCAL route, so the bundled chat host serves it and the
		// sidecar --ctx-size is its real window. Without it the dispatch guard would measure
		// against the static model table, which guesses from the model name (KOP-201).
		BundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
		Fallbacks:          fallbacks,
	}, nil)
	if err != nil {
		return ConfigExplainSeams{}, fmt.Errorf("build model service: %w", err)
	}
	model := strings.TrimSpace(cfg.Models.Primary)
	if !svc.RouteIsLocal(model) {
		return ConfigExplainSeams{}, fmt.Errorf(
			"the primary route (%s) is not local: this sweep is maintenance-class work over every "+
				"configuration field and is pinned to a local model so it can never bill a cloud provider. "+
				"Configure a local primary and re-run", model)
	}
	return ConfigExplainSeams{
		Answerer: configAnswerer{llm: svc, model: model, knowledge: knowledge},
		Judge:    configGradeJudge{llm: svc, model: model},
		Model:    model,
	}, nil
}

// authoredDefault reports whether a field's default can be contradicted at all.
//
// A `0` meaning "use the code default" is a SENTINEL, not a value: the runtime resolves it away, so an
// answer giving the EFFECTIVE default is correct and the literal zero is what misleads. 18 fields in
// one sweep were failed for exactly that -- agent.autonomy_max_react_turns resolves 0 -> 100, the
// model said 100, and the judge failed it against the project's own `0 = auto` convention (KOP-160 (#397)).
func authoredDefault(field selfknowledge.Field) bool {
	return selfknowledge.HasAuthoredValue(field.Default) && !field.DefaultIsAuto
}
