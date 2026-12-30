package db

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

var quickCheckTreePattern = regexp.MustCompile(`Tree (\d+) page`)
var quickCheckIndexPattern = regexp.MustCompile(`(?:wrong # of entries in index|missing from index) ([^\s]+)`)

var repairableDerivedObjects = map[string]struct{}{
	tablePipelineTraces:                           {},
	"react_traces":                              {},
	"turn_diagnostic_events":                    {},
	"sqlite_autoindex_turn_diagnostic_events_1": {},
	"idx_turn_diagnostic_events_turn_seq":       {},
	"idx_turn_diagnostic_events_created_at":     {},
	tableExerciseResults:                          {},
	"memory_fts":                                {},
	"memory_fts_data":                           {},
	"memory_fts_idx":                            {},
	"memory_fts_docsize":                        {},
	"memory_fts_content":                        {},
	"memory_fts_config":                         {},
	"idx_semantic_canonical":                    {},
	"idx_semantic_superseded_by":                {},
	"idx_semantic_state_effective":              {},
	"sqlite_autoindex_semantic_memory_1":        {},
	"sqlite_autoindex_semantic_memory_2":        {},
}

type derivedRepairAssessment struct {
	ReportLines []string
	Objects     []string
	Repairable  bool
}

type DerivedStructureRepairReport struct {
	Status     string   `json:"status"`
	Detail     string   `json:"detail"`
	Objects    []string `json:"objects,omitempty"`
	QuickCheck []string `json:"quick_check,omitempty"`
}

func isMalformedDatabaseError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "database disk image is malformed")
}

func (s *Store) maybeRepairDerivedCorruption(ctx context.Context, cause error) (bool, error) {
	if !isMalformedDatabaseError(cause) {
		return false, nil
	}

	s.repairMu.Lock()
	defer s.repairMu.Unlock()

	assessment, err := s.assessDerivedCorruption(ctx)
	if err != nil {
		return false, err
	}
	if len(assessment.ReportLines) == 1 && strings.EqualFold(strings.TrimSpace(assessment.ReportLines[0]), "ok") {
		return false, nil
	}
	if !assessment.Repairable {
		return false, fmt.Errorf("database corruption is not confined to rebuildable derived structures: %w", cause)
	}
	if err := s.backupDamagedDatabaseFiles(); err != nil {
		return false, err
	}
	if err := s.rebuildDerivedStructures(ctx); err != nil {
		return false, err
	}
	log.Warn().
		Strs("objects", assessment.Objects).
		Msg("repaired rebuildable derived database corruption")
	return true, nil
}

func (s *Store) assessDerivedCorruption(ctx context.Context) (derivedRepairAssessment, error) {
	lines, err := s.quickCheckLines(ctx)
	if err != nil {
		return derivedRepairAssessment{}, err
	}
	rootpages, err := s.rootpageNames(ctx)
	if err != nil {
		return derivedRepairAssessment{}, err
	}
	return s.assessQuickCheckReport(lines, rootpages)
}

func (s *Store) RepairDerivedStructures(ctx context.Context, repair bool) (DerivedStructureRepairReport, error) {
	assessment, err := s.assessDerivedCorruption(ctx)
	if err != nil {
		return DerivedStructureRepairReport{}, err
	}
	return s.repairDerivedStructuresFromAssessment(ctx, assessment, repair)
}

func (s *Store) repairDerivedStructuresFromAssessment(
	ctx context.Context,
	assessment derivedRepairAssessment,
	repair bool,
) (DerivedStructureRepairReport, error) {
	report := DerivedStructureRepairReport{
		Objects:    append([]string(nil), assessment.Objects...),
		QuickCheck: append([]string(nil), assessment.ReportLines...),
	}
	if len(assessment.ReportLines) == 1 && strings.EqualFold(strings.TrimSpace(assessment.ReportLines[0]), "ok") {
		report.Status = "healthy"
		report.Detail = "database quick_check ok"
		return report, nil
	}
	if !assessment.Repairable {
		report.Status = "needs_manual_action"
		if len(assessment.Objects) == 0 {
			report.Detail = "quick_check failed but affected objects could not be mapped to repairable derived structures"
		} else {
			report.Detail = "quick_check failure involves authoritative or unknown structures: " + strings.Join(assessment.Objects, ", ")
		}
		return report, nil
	}
	if !repair {
		report.Status = "needs_manual_action"
		report.Detail = "derived structures are repairable; rerun with repair enabled to back up and rebuild: " + strings.Join(assessment.Objects, ", ")
		return report, nil
	}
	if err := s.backupDamagedDatabaseFiles(); err != nil {
		return report, err
	}
	if err := s.rebuildDerivedStructures(ctx); err != nil {
		return report, err
	}
	report.Status = "repaired"
	report.Detail = "rebuilt repairable derived structures: " + strings.Join(assessment.Objects, ", ")
	return report, nil
}

func (s *Store) assessQuickCheckReport(lines []string, rootpages map[int]string) (derivedRepairAssessment, error) {
	if len(lines) == 1 && strings.EqualFold(strings.TrimSpace(lines[0]), "ok") {
		return derivedRepairAssessment{ReportLines: lines, Repairable: false}, nil
	}
	objects := make(map[string]struct{})
	for _, line := range lines {
		matches := quickCheckTreePattern.FindAllStringSubmatch(line, -1)
		for _, match := range matches {
			if len(match) < 2 {
				continue
			}
			rootpage := strings.TrimSpace(match[1])
			for page, name := range rootpages {
				if fmt.Sprint(page) == rootpage {
					objects[name] = struct{}{}
					break
				}
			}
		}
		indexMatches := quickCheckIndexPattern.FindAllStringSubmatch(line, -1)
		for _, match := range indexMatches {
			if len(match) < 2 {
				continue
			}
			objects[strings.TrimSpace(match[1])] = struct{}{}
		}
	}

	// fts5 corruption surfaces as lines naming an fts5 shadow table or an
	// "fts5:" engine error rather than a rootpage the tree/index patterns above
	// can resolve. memory_fts is always rebuildable from the authoritative memory
	// tables, so recognize these explicitly instead of bailing to
	// needs_manual_action. If non-derived corruption is also present, the
	// repairable-objects check below still keeps the assessment unrepairable.
	for _, line := range lines {
		low := strings.ToLower(line)
		if strings.Contains(low, "fts5") || strings.Contains(low, "memory_fts") {
			objects["memory_fts"] = struct{}{}
		}
	}

	if len(objects) == 0 {
		return derivedRepairAssessment{ReportLines: lines, Repairable: false}, nil
	}

	names := make([]string, 0, len(objects))
	for name := range objects {
		names = append(names, name)
		if _, ok := repairableDerivedObjects[name]; !ok {
			slices.Sort(names)
			return derivedRepairAssessment{ReportLines: lines, Objects: names, Repairable: false}, nil
		}
	}
	slices.Sort(names)
	return derivedRepairAssessment{ReportLines: lines, Objects: names, Repairable: true}, nil
}

func (s *Store) quickCheckLines(ctx context.Context) ([]string, error) {
	lines, err := s.integrityPragmaLines(ctx, `PRAGMA quick_check`)
	if err == nil || len(lines) > 0 {
		return lines, err
	}
	return s.integrityPragmaLines(ctx, `PRAGMA integrity_check`)
}

func (s *Store) integrityPragmaLines(ctx context.Context, pragma string) ([]string, error) {
	rows, err := s.writeDB.QueryContext(ctx, pragma)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			if len(lines) > 0 {
				return lines, nil
			}
			return nil, err
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		if len(lines) > 0 {
			return lines, nil
		}
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%s returned no rows", pragma)
	}
	return lines, nil
}

func (s *Store) rootpageNames(ctx context.Context) (map[int]string, error) {
	rows, err := s.writeDB.QueryContext(ctx, `SELECT rootpage, name FROM sqlite_master WHERE rootpage > 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int]string)
	for rows.Next() {
		var page int
		var name string
		if err := rows.Scan(&page, &name); err != nil {
			return nil, err
		}
		out[page] = name
	}
	return out, rows.Err()
}

func (s *Store) backupDamagedDatabaseFiles() error {
	if s.dbPath == "" || s.dbPath == ":memory:" || s.dbPath == "file::memory:" {
		return nil
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	for _, path := range []string{s.dbPath, s.dbPath + "-wal", s.dbPath + "-shm"} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		backupPath := path + ".corrupt." + stamp + ".bak"
		if err := copyFile(path, backupPath); err != nil {
			return fmt.Errorf("backup damaged database file %s: %w", path, err)
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func (s *Store) rebuildDerivedStructures(ctx context.Context) error {
	if _, err := s.writeDB.ExecContext(ctx, `DROP TABLE IF EXISTS react_traces`); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `DROP TABLE IF EXISTS pipeline_traces`); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `DROP TABLE IF EXISTS turn_diagnostic_events`); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `DROP TABLE IF EXISTS exercise_results`); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `DROP TABLE IF EXISTS memory_fts`); err != nil {
		return err
	}
	if err := s.initSchema(); err != nil {
		return err
	}
	if err := s.runMigrations(); err != nil {
		return err
	}
	if err := s.ensureOptionalColumns(); err != nil {
		return err
	}
	if err := s.rebuildMemoryFTS(ctx); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `REINDEX semantic_memory`); err != nil {
		return err
	}
	lines, err := s.quickCheckLines(ctx)
	if err != nil {
		return err
	}
	if len(lines) != 1 || !strings.EqualFold(strings.TrimSpace(lines[0]), "ok") {
		return fmt.Errorf("quick_check still failing after derived repair: %s", strings.Join(lines, " | "))
	}
	return nil
}

func (s *Store) rebuildMemoryFTS(ctx context.Context) error {
	statements := []string{
		`DELETE FROM memory_fts`,
		`INSERT INTO memory_fts (content, category, source_table, source_id)
		 SELECT content, classification, 'episodic_memory', id
		   FROM episodic_memory`,
		`INSERT INTO memory_fts (content, source_table, source_id, category)
		 SELECT COALESCE(category, '') || ' ' || COALESCE(key, '') || ': ' || value,
		        'semantic_memory', id, category
		   FROM semantic_memory`,
		`INSERT INTO memory_fts (content, category, source_table, source_id)
		 SELECT name || ': ' || steps, 'procedural', 'procedural_memory', id
		   FROM procedural_memory`,
		`INSERT INTO memory_fts (content, category, source_table, source_id)
		 SELECT COALESCE(entity_name, '') || ': ' || COALESCE(interaction_summary, ''),
		        'relationship', 'relationship_memory', id
		   FROM relationship_memory`,
		`INSERT INTO memory_fts (content, category, source_table, source_id)
		 SELECT subject || ' ' || relation || ' ' || object,
		        'knowledge_facts', 'knowledge_facts', id
		   FROM knowledge_facts`,
	}
	for _, stmt := range statements {
		if _, err := s.writeDB.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureMemoryFTSBackfilled(ctx context.Context) error {
	var ftsRows int
	if err := s.writeDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_fts`).Scan(&ftsRows); err != nil {
		return err
	}
	if ftsRows > 0 {
		return nil
	}
	var sourceRows int
	err := s.writeDB.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM episodic_memory) +
			(SELECT COUNT(*) FROM semantic_memory) +
			(SELECT COUNT(*) FROM procedural_memory) +
			(SELECT COUNT(*) FROM relationship_memory) +
			(SELECT COUNT(*) FROM knowledge_facts)
	`).Scan(&sourceRows)
	if err != nil {
		return err
	}
	if sourceRows == 0 {
		return nil
	}
	if err := s.rebuildMemoryFTS(ctx); err != nil {
		return err
	}
	log.Warn().
		Int("source_rows", sourceRows).
		Msg("rebuilt empty memory_fts from authoritative memory tables")
	return nil
}
