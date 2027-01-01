// explain_check.go — `roboticus config explain-check`: does the agent actually understand its own
// configuration?
//
// KOP-92 (#325)'s bar is that there is nothing about its own configuration the agent cannot explain. Three
// things had to be true for that, and only the first two were gated before this command existed:
// the reference is generated from source and kept current; every field's facts come back through
// the agent's own retrieval; and the model, given those facts, produces a correct explanation.
// Nothing asked the third, which is the one the claim is actually about.
//
// The sampled tier is for routine use, the full sweep is the release gate, and the report always
// states which it was.
package configcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/keystore"
	"roboticus/internal/productknowledge"
	"roboticus/internal/selfknowledge"
)

var (
	explainCheckSample int
	explainCheckAll    bool
)

var configExplainCheckCmd = &cobra.Command{
	Use:   "explain-check",
	Short: "Ask the agent to explain every configuration setting and grade the answers",
	Long: "Drives the local model over the configuration field manifest, asking it to explain each " +
		"setting from its own knowledge substrate, and grades every answer against the authoritative " +
		"facts in source.\n\n" +
		"Pinned to a LOCAL model with escalation disabled: this is maintenance-class work over " +
		"hundreds of fields and must never bill a cloud provider.\n\n" +
		"Sampled by default because a full sweep is one model call per field. --all runs every " +
		"field and is the release gate; the report always states which was run.",
	// A failed sweep is a RESULT, not a usage error. Cobra's default dumps the full flag list under
	// the failure, which buries the field list the run exists to produce and reads as if the command
	// was invoked wrongly. It cost a live diagnosis a wrong first hypothesis.
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		fields, err := loadFieldManifest()
		if err != nil {
			return err
		}

		knowledge, kerr := productknowledge.NewServiceFromCandidates(
			productknowledge.CandidateRoots(core.ConfigDir() + "/product-knowledge"))
		if kerr != nil {
			// Fail rather than sweep blind: without the pack the answerer has no evidence, so every
			// field would fail for one reason that has nothing to do with the model. That is a
			// broken run reported as a catastrophic result.
			return fmt.Errorf("product knowledge unavailable, so the sweep would grade the pack's "+
				"absence rather than the agent: %w", kerr)
		}

		ks, _ := keystore.OpenKeystoreMachineForConfig(&cfg)
		seams, err := daemon.BuildConfigExplainSeams(&cfg, ks, knowledge)
		if err != nil {
			return fmt.Errorf("cannot run the sweep: %w", err)
		}

		size := explainCheckSample
		if explainCheckAll {
			size = 0
		}
		// The progress line is chatter, and chatter on stdout ahead of a JSON document makes the
		// document unparseable.
		jsonOut := viper.GetBool("json")
		if !jsonOut {
			fmt.Printf("Asking %s about %d configuration fields...\n\n", seams.Model, sweepSize(size, len(fields)))
		}

		report := selfknowledge.SweepSampled(context.Background(), fields, size, seams.Answerer, seams.Judge)

		if jsonOut {
			return emitExplainCheckJSON(report, seams.Model)
		}

		fmt.Println(report.Summary())
		fmt.Printf("model: %s\n", seams.Model)
		if len(report.Sampled) > 0 {
			// A silent cap reads as full coverage. The sample is printed in full, every time.
			fmt.Printf("sampled fields: %s\n", strings.Join(report.Sampled, ", "))
		}
		if out := selfknowledge.FailureReport(report); out != "" {
			fmt.Printf("\n%s\n", out)
			return fmt.Errorf("%d of %d fields asked were not explained correctly", len(report.Misses), report.Asked)
		}
		if !report.Complete() {
			fmt.Println("\nNo regression found in the fields asked. Run with --all for the full sweep " +
				"before claiming every field is explainable.")
		}
		return nil
	},
}

// explainCheckReport is the machine-readable sweep result.
//
// The global --json flag was accepted and IGNORED here, so anything parsing this command got prose.
// That is not only a broken contract: it pushed a live diagnosis onto the human report's TRUNCATED
// answer previews, which is how a wrong hypothesis about the grader survived several steps. The
// answer and the verdict are carried in FULL for exactly that reason. See Rule 17: diagnosing from
// recorded state requires the state to be recorded, in exact bytes rather than rendered previews.
type explainCheckReport struct {
	Model    string             `json:"model"`
	Total    int                `json:"total"`
	Asked    int                `json:"asked"`
	Passed   int                `json:"passed"`
	Coverage float64            `json:"coverage_percent"`
	Complete bool               `json:"complete"`
	Sampled  []string           `json:"sampled,omitempty"`
	Misses   []explainCheckMiss `json:"misses"`
}

type explainCheckMiss struct {
	TOMLPath string `json:"toml_path"`
	Answer   string `json:"answer"`
	Reason   string `json:"reason"`
	// Error is set when no verdict could be obtained. An unreachable judge is not a pass, and it is
	// a distinct outcome from a wrong answer.
	Error string `json:"error,omitempty"`
}

// emitExplainCheckJSON writes the structured report and preserves the command's exit semantics: a
// sweep with misses still fails, so a machine consumer cannot read a green exit off a red run.
func emitExplainCheckJSON(report selfknowledge.Report, model string) error {
	out := explainCheckReport{
		Model:    model,
		Total:    report.Total,
		Asked:    report.Asked,
		Passed:   report.Passed,
		Coverage: report.Coverage(),
		Complete: report.Complete(),
		Sampled:  report.Sampled,
		Misses:   make([]explainCheckMiss, 0, len(report.Misses)),
	}
	for _, m := range report.Misses {
		out.Misses = append(out.Misses, explainCheckMiss{
			TOMLPath: m.TOMLPath, Answer: m.Answer, Reason: m.Reason, Error: m.Err,
		})
	}
	cmdutil.PrintJSON(out)
	if len(report.Misses) > 0 {
		return fmt.Errorf("%d of %d fields asked were not explained correctly", len(report.Misses), report.Asked)
	}
	return nil
}

func sweepSize(size, total int) int {
	if size <= 0 || size >= total {
		return total
	}
	return size
}

// loadFieldManifest enumerates configuration fields through the SAME generator the reference is
// built from, so the sweep can never walk a stale hand-kept list.
func loadFieldManifest() ([]selfknowledge.Field, error) {
	out, err := exec.Command("go", "run", "./cmd/gen-config-doc", "-fields-json").Output()
	if err != nil {
		return nil, fmt.Errorf("enumerate configuration fields (run from the repository root): %w", err)
	}
	var raw []struct {
		TOMLPath      string `json:"toml_path"`
		Purpose       string `json:"purpose"`
		Type          string `json:"type"`
		Default       string `json:"default"`
		Permitted     string `json:"permitted"`
		DefaultIsAuto bool   `json:"default_is_auto"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse field manifest: %w", err)
	}
	fields := make([]selfknowledge.Field, 0, len(raw))
	for _, r := range raw {
		fields = append(fields, selfknowledge.Field{
			TOMLPath: r.TOMLPath, Purpose: r.Purpose, Type: r.Type,
			Default: r.Default, Permitted: r.Permitted, DefaultIsAuto: r.DefaultIsAuto,
		})
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("the field manifest is empty")
	}
	return fields, nil
}

func init() {
	configExplainCheckCmd.Flags().IntVar(&explainCheckSample, "sample", 20,
		"How many fields to ask (evenly spread across the manifest, deterministic)")
	configExplainCheckCmd.Flags().BoolVar(&explainCheckAll, "all", false,
		"Ask every field. This is the release gate; expect one model call per field")
}
