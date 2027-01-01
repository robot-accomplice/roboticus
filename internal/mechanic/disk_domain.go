// disk_domain.go — Mechanic DISK domain (disk-reclaim of safety/undo artifacts).
//
// diskDomain is the TierProposeOnly domain that reclaims the backup/undo detritus
// the mechanic and the config-writer create but never prune: verified DB
// snapshots, corruption forensics, recovery snapshots, unpruned config-file
// backups, ad-hoc backups/ entries, and superseded model weights. It is the
// systemic fix for the mechanic-charter gap where those artifacts hoard disk with
// no retention policy.
//
// SAFETY MODEL (mirrors workspaceDomain):
//   - Propose-only: apply=false surfaces candidates and mutates nothing; apply=true
//     runs only after operator confirmation through the runner's tier choke point.
//   - Retention IS the reversibility: each class keeps the newest N artifacts, so
//     the recovery window we promise is always retained; only redundant/regenerable
//     copies beyond N are reclaimed. Orphaned GGUFs are re-downloaded on demand.
//   - Containment: every deletion is re-verified inside the class's scanned root via
//     core.IsPathAllowed, so the domain can never act outside the instance tree.
//   - Per-item resilient + fail-loud: a single delete error is recorded as a Failed
//     action and the batch continues; a scan/gather error (can't plan the reclaim)
//     surfaces via report.Err and aborts the pass.
//   - The live DB, live wal/shm, and live config files are never candidates by
//     construction (they are excluded by every gatherer's signature).

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/browser"
	"roboticus/internal/browserruntime"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func (d diskDomain) Name() string   { return DomainDisk }
func (d diskDomain) Tier() RiskTier { return TierProposeOnly }

// diskRetention holds the resolved keep-counts for each reclaim class (already
// defaulted via MechanicConfig.EffectiveDisk*).
type diskRetention struct {
	dbSnapshots int
	corrupt     int
	recovery    int
	adHoc       int
	// captureStrayAge is an AGE floor, not a keep count: stray capture dirs are
	// not a retained population, so nothing is kept back for recovery.
	captureStrayAge time.Duration
	// orphanProfileIdle is the second age floor: identity already excludes the live
	// profile, so this only guards a browser still writing to a profile the config
	// no longer names.
	orphanProfileIdle time.Duration
}

// diskDomain reclaims safety/undo artifacts under the instance tree. All paths are
// resolved once from the effective config so Repair is pure filesystem work.
type diskDomain struct {
	cfg         *core.Config
	instanceDir string
	dbPath      string
	configPaths []string // live config files whose unpruned siblings are swept
	// liveProfile is the browser profile that WILL be used, resolved through the same
	// single source the daemon launches with. It is the one profile reclaim must never
	// touch: deleting it destroys the agent's logged-in sessions.
	liveProfile  string
	profileRoots []string
	ret          diskRetention
	// weightReclaimGranted is the config half of the authority to delete model weights on a
	// wholesale apply; the other half is the operator naming the item explicitly.
	weightReclaimGranted bool
	// instanceExplicit records whether the config NAMED this instance. False means
	// instanceDir came from the process-wide fallback, which is the operator's live
	// instance, and no reclaim may run against a guess.
	instanceExplicit bool
}

// newDiskDomain resolves every managed path + retention count from the effective
// config. configPath is the live roboticus.toml; FIRMWARE.toml siblings in the
// agent workspace are swept too when a workspace is configured.
func newDiskDomain(cfg *core.Config, configPath string) diskDomain {
	var configPaths []string
	if p := strings.TrimSpace(configPath); p != "" {
		configPaths = append(configPaths, p)
	}
	if ws := strings.TrimSpace(cfg.Agent.Workspace); ws != "" {
		configPaths = append(configPaths, filepath.Join(ws, "FIRMWARE.toml"))
	}
	m := cfg.Mechanic
	instanceDir, instanceExplicit := core.InstanceDirExplicit(cfg)
	return diskDomain{
		cfg:                  cfg,
		instanceDir:          instanceDir,
		dbPath:               strings.TrimSpace(cfg.Database.Path),
		configPaths:          configPaths,
		liveProfile:          browserruntime.ResolveProfileDir(*cfg, configPath),
		profileRoots:         managedProfileRoots(cfg, configPath),
		weightReclaimGranted: m.DiskReclaimModelWeights,
		instanceExplicit:     instanceExplicit,
		ret: diskRetention{
			dbSnapshots:       m.EffectiveDiskDBSnapshotRetentionCount(),
			corrupt:           m.EffectiveDiskCorruptForensicRetentionCount(),
			recovery:          m.EffectiveDiskRecoveryRetentionCount(),
			adHoc:             m.EffectiveDiskAdHocBackupRetentionCount(),
			captureStrayAge:   m.EffectiveDiskCaptureStrayMaxAge(),
			orphanProfileIdle: m.EffectiveDiskOrphanProfileMinIdle(),
		},
	}
}

// reclaimClass is one retention pass: a labelled set of over-retention entries to
// reclaim, the scan root they must stay contained within, and the reversal note
// describing the retained recovery window.
type reclaimClass struct {
	label    string
	root     string
	reversal string
	remove   []reclaimEntry
	// requiresConsent marks a class whose deletion is the OPERATOR'S decision rather than routine
	// hygiene, so a wholesale apply must not sweep it up. Satisfied by either half of the authority
	// the operator described: naming the item explicitly (the prompt), or a config grant.
	requiresConsent bool
}

// DiskReclaimResult is the typed Detail of a disk pass: the instance tree scanned
// and the reclaim candidate count + total bytes (proposed, or freed on apply).
type DiskReclaimResult struct {
	InstanceDir string `json:"instance_dir"`
	Candidates  int    `json:"candidates"`
	Bytes       int64  `json:"bytes"`
	// SkippedProfiles is every managed browser profile the scan found and did not propose, with the
	// reason. It is the record that explains a profile that is never reclaimed.
	SkippedProfiles []SkippedProfile `json:"skipped_profiles,omitempty"`
}

// Repair scans every reclaim class. apply=false populates Proposed only (no
// mutation); apply=true deletes each over-retention artifact and records Applied.
// It is idempotent: once the older artifacts are reclaimed, a re-run finds none.
// apply=true reclaims EVERY candidate (wholesale); the runner routes a confirmed
// apply with a per-item Selection through RepairSelected instead.
func (d diskDomain) Repair(_ context.Context, apply bool) (DomainReport, error) {
	return d.reclaim(apply, nil)
}

// RepairSelected is the subset-apply variant (selectiveRepairer): it reclaims only
// the candidates the operator accepted, keyed by Action.Key. A nil Selection
// reclaims everything (identical to Repair(ctx, true)).
func (d diskDomain) RepairSelected(_ context.Context, sel Selection) (DomainReport, error) {
	return d.reclaim(true, sel)
}

// reclaim scans every class and, when apply is set, reclaims each accepted
// candidate (sel filters; nil sel accepts all). Propose mode ignores sel and
// surfaces every candidate with its stable key.
func (d diskDomain) reclaim(apply bool, sel Selection) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	classes, skippedProfiles, err := d.classes()
	if err != nil {
		report.Err = err
		return report, err
	}

	// Count what emit actually proposed (apply=false) or freed (apply=true), NOT the
	// full removal set: a containment-skipped or per-item-failed entry is never
	// counted, so the returned "bytes freed" reflects real work (Rule 14 telemetry).
	// Per-item apply failures are recorded in report.Failed and never abort the
	// remaining classes.
	var candidates int
	var bytes int64
	for _, c := range classes {
		n, b := d.emit(c, apply, sel, &report)
		candidates += n
		bytes += b
	}
	report.Detail = DiskReclaimResult{InstanceDir: d.instanceDir, Candidates: candidates, Bytes: bytes, SkippedProfiles: skippedProfiles}
	return report, nil
}

// diskKey derives a reclaim candidate's stable Selection key from its absolute
// path (unique within the instance tree and identical across the propose and apply
// scans). It is the single source of the key format shared by emit's propose and
// apply branches.
func diskKey(path string) string { return "disk:" + path }

// classes gathers every reclaim class and computes its over-retention removal set.
// A gatherer error is fail-loud (returned), never a silent empty class.
func (d diskDomain) classes() ([]reclaimClass, []SkippedProfile, error) {
	// REFUSE to plan any reclaim for an instance the config did not NAME. Every
	// class below deletes from d.instanceDir, and InstanceDir falls back to the
	// operator's live ~/.roboticus when a config carries no database path. A unit
	// test passing an empty &Config{} therefore pointed the whole reclaim at
	// production and removed 9 GB of model weights. The tier gate, the consent
	// gate and the referenced-weight guard all behaved correctly; they were aimed
	// at the wrong instance. Scanning nothing is the only safe answer when the
	// instance is a guess.
	if !d.instanceExplicit {
		return nil, nil, nil
	}

	var out []reclaimClass

	// 1. Verified DB snapshots (backups/database/*.db) — keep newest N.
	dbDir := filepath.Join(d.instanceDir, backupsDirName, dbBackupSubdir)
	snaps, err := gatherDBSnapshots(dbDir)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan DB snapshots: %w", err)
	}
	out = append(out, reclaimClass{
		label: "db-snapshot", root: dbDir,
		reversal: fmt.Sprintf("redundant DB snapshot; the newest %d verified snapshots are retained as the recovery set", d.ret.dbSnapshots),
		remove:   planRetention(snaps, d.ret.dbSnapshots),
	})

	// 2. Corruption forensics (<db>*.corrupt.<stamp>.bak) — keep newest N complete sets.
	if d.dbPath != "" {
		groups, err := gatherCorruptForensics(d.dbPath)
		if err != nil {
			return nil, nil, fmt.Errorf("disk domain: scan corruption forensics: %w", err)
		}
		out = append(out, reclaimClass{
			label: "corrupt-forensic", root: filepath.Dir(d.dbPath),
			reversal: fmt.Sprintf("corruption forensic copy; the newest %d event set(s) are retained", d.ret.corrupt),
			remove:   planRetentionGroups(groups, d.ret.corrupt),
		})
	}

	// 3. Recovery snapshots (recovery/<event>/) — keep newest N dirs.
	recDir := filepath.Join(d.instanceDir, recoveryDirName)
	recs, err := gatherRecoveryDirs(recDir)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan recovery snapshots: %w", err)
	}
	out = append(out, reclaimClass{
		label: "recovery-snapshot", root: recDir,
		reversal: fmt.Sprintf("recovery snapshot; the newest %d are retained", d.ret.recovery),
		remove:   planRetention(recs, d.ret.recovery),
	})

	// 4. Unpruned config-file backup siblings — keep newest N per config file.
	var configBases []string
	for _, cp := range d.configPaths {
		configBases = append(configBases, filepath.Base(cp))
		sibs, err := gatherConfigSiblings(cp)
		if err != nil {
			return nil, nil, fmt.Errorf("disk domain: scan config siblings: %w", err)
		}
		out = append(out, reclaimClass{
			label: "config-backup", root: filepath.Dir(cp),
			reversal: fmt.Sprintf("unpruned config backup; the newest %d are retained (restore any from the retained set)", d.ret.adHoc),
			remove:   planRetention(sibs, d.ret.adHoc),
		})
	}

	// 5. Ad-hoc backups/ entries (migration dirs + loose files) — keep newest N.
	backupsDir := filepath.Join(d.instanceDir, backupsDirName)
	adhoc, err := gatherBackupsAdHoc(backupsDir, configBases)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan ad-hoc backups: %w", err)
	}
	out = append(out, reclaimClass{
		label: "adhoc-backup", root: backupsDir,
		reversal: fmt.Sprintf("unclassified backup; the newest %d are retained", d.ret.adHoc),
		remove:   planRetention(adhoc, d.ret.adHoc),
	})

	// 6. Superseded model weights — reclaim every orphaned GGUF (regenerable).
	orphans, err := llm.OrphanedGGUFs(d.cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan orphaned model weights: %w", err)
	}
	if len(orphans) > 0 {
		embDir := filepath.Dir(orphans[0].Path)
		var remove []reclaimEntry
		for _, o := range orphans {
			remove = append(remove, reclaimEntry{Path: o.Path, SizeBytes: o.SizeBytes})
		}
		out = append(out, reclaimClass{
			label: "orphan-gguf", root: embDir,
			// The reversal is stated honestly: re-acquiring a weight is a MULTI-GIGABYTE download,
			// not an undo. The previous wording ("re-downloaded automatically if its model is
			// re-enabled") described the deletion as cheap to reverse, which is how a 17 GB reclaim
			// reads as routine hygiene.
			reversal:        "orphaned model weight; recovering it means re-downloading the full weights",
			remove:          remove,
			requiresConsent: true,
		})
	}
	// 6b. Broken model-weight links, *.gguf entries that no longer resolve to any
	// weights (a dangling symlink whose target was deleted; a link across instance
	// trees is the observed case, so a cleanup in one instance breaks the other).
	//
	// Deliberately NOT consent-gated, unlike class 6. That gate exists because
	// deleting a real weight costs a multi-gigabyte re-download, but these hold no
	// weights at all, so the gate was protecting a pointer of a few dozen bytes and
	// routine cleanup could never remove it. Two sat on a dev instance indefinitely
	// for exactly that reason. Referenced entries are excluded: deleting a pinned
	// weight frees nothing and restores nothing, and the sidecar's ProvisionGGUF
	// already re-downloads a pinned weight that fails to resolve.
	brokenLinks, err := llm.BrokenGGUFs(d.cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan broken model-weight links: %w", err)
	}
	var brokenRemove []reclaimEntry
	var brokenRoot string
	for _, b := range brokenLinks {
		if b.Referenced {
			continue
		}
		brokenRoot = filepath.Dir(b.Path)
		brokenRemove = append(brokenRemove, reclaimEntry{Path: b.Path, SizeBytes: b.SizeBytes})
	}
	if len(brokenRemove) > 0 {
		out = append(out, reclaimClass{
			label: "broken-gguf-link", root: brokenRoot,
			reversal: "a link to model weights that no longer exist; removing it loses nothing, " +
				"and re-creating the link would not bring the weights back",
			remove: brokenRemove,
		})
	}
	// 7. Stranded media-capture scratch dirs in the SYSTEM temp area — reclaim
	// every one past the stray age floor. Unlike every class above, these sit
	// outside the instance tree, which is exactly why nothing had ever seen them.
	tempRoot := os.TempDir()
	strays, err := gatherStrandedCaptureDirs(tempRoot, d.ret.captureStrayAge, time.Now())
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan stranded capture dirs: %w", err)
	}
	out = append(out, reclaimClass{
		label: "capture-stray", root: tempRoot,
		reversal: fmt.Sprintf("stranded media-capture scratch dir older than %s; its capture is long over and the media it fed was already delivered or lost with the crashed run", d.ret.captureStrayAge),
		remove:   strays,
	})

	// 8. Orphaned managed browser profiles — a Chrome profile the browser will never
	// open again, left behind when the managed default moved. Reclaimed whole; the
	// live profile is excluded by identity, never by age.
	orphanProfiles, skippedProfiles, err := gatherOrphanedBrowserProfiles(d.profileRoots, d.liveProfile, d.ret.orphanProfileIdle, time.Now(), browser.ProfileOwnerLiveness)
	if err != nil {
		return nil, nil, fmt.Errorf("disk domain: scan orphaned browser profiles: %w", err)
	}
	for _, p := range orphanProfiles {
		out = append(out, reclaimClass{
			label: "orphan-browser-profile", root: filepath.Dir(p.Path),
			reversal: "orphaned browser profile: not the profile this instance will use, and idle since. NOT regenerable -- any logins saved in THIS profile go with it (the live profile's sessions are untouched)",
			remove:   []reclaimEntry{p},
		})
	}

	return out, skippedProfiles, nil
}

// emit proposes (apply=false) or reclaims (apply=true) each entry in a class,
// re-verifying containment and failing loud on a delete error. It returns the count
// and total bytes of the entries it ACTUALLY proposed/freed (excluding
// containment-skipped entries, and on an apply error the entries never reached), so
// the caller's telemetry reflects real work rather than the full removal set.
func (d diskDomain) emit(c reclaimClass, apply bool, sel Selection, report *DomainReport) (count int, bytes int64) {
	for _, e := range c.remove {
		if !core.IsPathAllowed(e.Path, c.root, nil) {
			continue // containment belt-and-suspenders: never act outside the scan root
		}
		key := diskKey(e.Path)
		// On apply, skip candidates the operator declined (nil sel accepts all).
		if apply && !sel.Accepts(key) {
			continue
		}
		rel := displayPath(e.Path, d.instanceDir)
		// A consent-gated class is never swept up by a WHOLESALE apply. Deleting a model weight is
		// the operator's decision, not routine hygiene, and a blanket repair treats a 17 GB model
		// exactly like a stale temp file. Authority comes from either half of what the operator
		// specified: naming this item explicitly (the prompt), or a config grant. Absent both, the
		// candidate is still REPORTED so the reclaimable space stays visible -- withholding the
		// deletion must not also withhold the information.
		if apply && c.requiresConsent && !d.weightReclaimGranted && !sel.NamesExplicitly(key) {
			report.Proposed = append(report.Proposed, Action{
				Key: key,
				Summary: fmt.Sprintf("%s: %s (%s) reclaimable, NOT deleted: model weights are not removed by a "+
					"wholesale repair", c.label, rel, HumanizeReclaimBytes(e.SizeBytes)),
				Reversal: "select this item explicitly, or set mechanic.disk_reclaim_model_weights to grant it",
			})
			continue
		}
		if !apply {
			report.Proposed = append(report.Proposed, Action{
				Key:      key,
				Summary:  fmt.Sprintf("%s: %s (%s) reclaimable", c.label, rel, HumanizeReclaimBytes(e.SizeBytes)),
				Reversal: "decline the proposal; nothing is deleted until confirmed",
			})
			count++
			bytes += e.SizeBytes
			continue
		}
		if err := removeReclaimEntry(e); err != nil {
			// Per-item apply resilience: one entry's delete failure is recorded and the
			// batch continues, so a single locked/busy file never abandons the rest of
			// the accepted reclaim set.
			report.Failed = append(report.Failed, Action{
				Key:     key,
				Summary: fmt.Sprintf("%s: %s (%s)", c.label, rel, HumanizeReclaimBytes(e.SizeBytes)),
				Error:   fmt.Sprintf("reclaim %q: %v", rel, err),
			})
			continue
		}
		report.Applied = append(report.Applied, Action{
			Summary:  fmt.Sprintf("%s: reclaimed %s (%s)", c.label, rel, HumanizeReclaimBytes(e.SizeBytes)),
			Reversal: c.reversal,
		})
		count++
		bytes += e.SizeBytes
	}
	return count, bytes
}

// removeReclaimEntry deletes an entry: RemoveAll for a directory snapshot, Remove
// for a file. This is the single mutation point of the disk domain.
func removeReclaimEntry(e reclaimEntry) error {
	if e.IsDir {
		return os.RemoveAll(e.Path)
	}
	return os.Remove(e.Path)
}

// displayPath renders a path relative to the instance dir for readable reports,
// falling back to the base name when it is not under the instance dir.
func displayPath(path, instanceDir string) string {
	if rel, err := filepath.Rel(instanceDir, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return filepath.Base(path)
}

// HumanizeReclaimBytes renders a byte count for the reclaim report.
func HumanizeReclaimBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
