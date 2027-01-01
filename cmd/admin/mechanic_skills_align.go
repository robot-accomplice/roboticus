package admin

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
)

// skillsAlignment describes how the configured skills directory relates to the
// canonical instance skills directory and where the skill files actually live.
type skillsAlignment struct {
	Configured       string   // where config currently points the skills loader (SkillsDir)
	Canonical        string   // the canonical instance skills dir (InstanceDir/skills)
	Current          string   // where the skill files actually live (the populated location)
	ConfiguredSkills []string // skill-shaped entries under Configured
	CanonicalSkills  []string // skill-shaped entries under Canonical
	Misaligned       bool     // config points somewhere other than the canonical dir
}

func detectSkillsAlignment(cfg core.Config) skillsAlignment {
	configured := filepath.Clean(core.SkillsDir(&cfg))
	canonical := filepath.Clean(filepath.Join(core.InstanceDir(&cfg), "skills"))
	a := skillsAlignment{
		Configured:       configured,
		Canonical:        canonical,
		ConfiguredSkills: listSkillEntries(configured),
		CanonicalSkills:  listSkillEntries(canonical),
		Misaligned:       configured != canonical,
	}
	// The skills physically live at whichever location is populated; prefer the
	// canonical default when it has content.
	switch {
	case len(a.CanonicalSkills) > 0:
		a.Current = canonical
	case len(a.ConfiguredSkills) > 0:
		a.Current = configured
	default:
		a.Current = canonical
	}
	return a
}

// listSkillEntries returns the skill-shaped entries in dir — subdirectories and
// top-level *.md files, excluding hidden entries. Returns nil when dir is absent.
func listSkillEntries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if e.IsDir() || strings.EqualFold(filepath.Ext(name), ".md") {
			out = append(out, name)
		}
	}
	return out
}

// mergeSkillEntries copies skill-shaped entries from src into dst, NEVER
// overwriting: an entry whose name already exists in dst is skipped and reported,
// so no existing skill is clobbered. Originals are left in place (non-destructive).
func mergeSkillEntries(src, dst string) (copied, skipped []string, err error) {
	if err = os.MkdirAll(dst, 0o755); err != nil {
		return nil, nil, err
	}
	for _, name := range listSkillEntries(src) {
		to := filepath.Join(dst, name)
		if _, statErr := os.Stat(to); statErr == nil {
			skipped = append(skipped, name)
			continue
		}
		if err = copyPath(filepath.Join(src, name), to); err != nil {
			return copied, skipped, fmt.Errorf("copy %s: %w", name, err)
		}
		copied = append(copied, name)
	}
	return copied, skipped, nil
}

// copyPath copies a file or directory tree from src to dst (dst must not exist).
func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyFileExcl(src, dst, info.Mode())
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(src, p)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		return copyFileExcl(p, target, fi.Mode())
	})
}

func copyFileExcl(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// resolveSkillsAlignment detects and (interactively) repairs a skills-directory
// misalignment: config pointing the skills loader somewhere other than the
// canonical instance skills dir, so a populated canonical dir is ignored. It
// offers three choices (move-to-canonical / adopt-current / do nothing) and
// rewrites config comment-preservingly. Non-interactive/JSON runs surface it as
// needs_manual_action without changing anything (prompt-first contract).
func resolveSkillsAlignment(cfg core.Config, report map[string]any, jsonOut bool) {
	a := detectSkillsAlignment(cfg)
	if !a.Misaligned {
		report[mechanicCheckSkillsDirAlignment] = map[string]any{"status": "healthy", "skills_dir": a.Configured}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: "healthy", Detail: a.Configured + " (canonical)"})
		}
		return
	}

	summary := fmt.Sprintf("config points skills at %s, but %d skill(s) live at the canonical %s", a.Configured, len(a.CanonicalSkills), a.Canonical)

	if jsonOut || !isInteractiveStdin() {
		report[mechanicCheckSkillsDirAlignment] = map[string]any{
			"status": mechanicStatusNeedsManualAction, "configured": a.Configured, "canonical": a.Canonical,
			"current": a.Current, "options": []string{"move-to-canonical", "adopt-current", "skip"},
		}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "skills_dir_alignment", Status: "needs_manual_action", Detail: summary + "; re-run `roboticus mechanic repair` interactively to resolve"})
		}
		return
	}

	printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: mechanicStatusNeedsManualAction, Detail: summary})
	fmt.Println("    1) Move skills to the canonical location (" + a.Canonical + ") and point config there")
	fmt.Println("    2) Update config to point at the current location (" + a.Current + ")")
	fmt.Println("    3) Do nothing")
	choice := readMechanicChoice("    Choose [1/2/3]: ", []string{"1", "2", "3"})
	path := cmdutil.EffectiveConfigPath()

	switch choice {
	case "1":
		// Consolidate at canonical. Merge only when the configured location is a
		// dedicated skills dir (basename "skills"); a shared dir (e.g. the
		// workspace) is never bulk-copied — its skills, if any, already live at
		// canonical, so we just repoint config (blank -> canonical default).
		var copied, skipped []string
		var mergeErr error
		if filepath.Base(a.Configured) == "skills" && a.Configured != a.Canonical {
			copied, skipped, mergeErr = mergeSkillEntries(a.Configured, a.Canonical)
		}
		backup, cfgErr := core.SetConfigSkillsDirectory(path, "")
		report[mechanicCheckSkillsDirAlignment] = map[string]any{
			"status": "repaired", "action": "move-to-canonical", "canonical": a.Canonical,
			"copied": copied, "skipped": skipped, "backup": backup,
			"merge_error": errString(mergeErr), "config_error": errString(cfgErr),
		}
		if mergeErr != nil || cfgErr != nil {
			printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: "failed", Detail: firstErr(mergeErr, cfgErr)})
			return
		}
		detail := "config skills.directory cleared -> canonical " + a.Canonical
		if len(copied) > 0 || len(skipped) > 0 {
			detail += fmt.Sprintf("; merged %d, skipped %d existing (originals left at %s)", len(copied), len(skipped), a.Configured)
		}
		printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: "repaired", Detail: detail})
	case "2":
		backup, cfgErr := core.SetConfigSkillsDirectory(path, a.Current)
		report[mechanicCheckSkillsDirAlignment] = map[string]any{"status": "repaired", "action": "adopt-current", "directory": a.Current, "backup": backup, "config_error": errString(cfgErr)}
		if cfgErr != nil {
			printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: "failed", Detail: cfgErr.Error()})
			return
		}
		printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: "repaired", Detail: "config skills.directory -> " + a.Current})
	default:
		report[mechanicCheckSkillsDirAlignment] = map[string]any{"status": mechanicStatusNeedsManualAction, "action": "skip"}
		printMechanicAction(mechanicRepairAction{Name: mechanicCheckSkillsDirAlignment, Status: mechanicStatusNeedsManualAction, Detail: "left unchanged"})
	}
}

func readMechanicChoice(prompt string, valid []string) string {
	fmt.Print(prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return ""
	}
	ans := strings.TrimSpace(line)
	for _, v := range valid {
		if ans == v {
			return ans
		}
	}
	return ""
}

func errString(e error) string {
	if e == nil {
		return ""
	}
	return e.Error()
}

func firstErr(errs ...error) string {
	for _, e := range errs {
		if e != nil {
			return e.Error()
		}
	}
	return ""
}
