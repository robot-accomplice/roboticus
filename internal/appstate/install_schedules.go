package appstate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
)

// scheduleFile is one app-bundled schedules/*.toml. requires_feature names a
// manifest feature; the cron worker skips the job until that feature's settings are set.
// It has no delivery fields: an app package must not choose where a job's output goes,
// or it could send operator data to a recipient the operator never approved.
type scheduleFile struct {
	Name            string         `toml:"name"`
	Description     string         `toml:"description"`
	Kind            string         `toml:"kind"`
	Expr            string         `toml:"expr"`
	EveryMs         *int64         `toml:"every_ms"`
	RequiresFeature string         `toml:"requires_feature"`
	Payload         map[string]any `toml:"payload"`
}

// installSchedules installs an app's bundled schedules/*.toml as cron jobs. Each job
// is created at External authority: an app package is not operator-authored, so its
// runs must not inherit operator authority. Reinstall is idempotent through
// CreateJobRecord's equivalent-job lookup.
func installSchedules(ctx context.Context, store *db.Store, dir string, decls []configstate.AppSettingDecl, configuredAgentID string) (int, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read schedules dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installSchedulesFromRoot(ctx, store, root, decls, configuredAgentID)
}

func installSchedulesFromSubdir(ctx context.Context, store *db.Store, srcRoot *os.Root, subdir string, decls []configstate.AppSettingDecl, configuredAgentID string) (int, error) {
	root, err := srcRoot.OpenRoot(subdir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read schedules dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installSchedulesFromRoot(ctx, store, root, decls, configuredAgentID)
}

func installSchedulesFromRoot(ctx context.Context, store *db.Store, root *os.Root, decls []configstate.AppSettingDecl, configuredAgentID string) (int, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read schedules dir: %w", err)
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		data, err := root.ReadFile(e.Name())
		if err != nil {
			return count, fmt.Errorf("schedule %s: %w", e.Name(), err)
		}
		job, err := parseSchedule(data, decls, configuredAgentID)
		if err != nil {
			return count, fmt.Errorf("schedule %s: %w", e.Name(), err)
		}
		if _, err := cronstate.CreateJobRecord(ctx, store, job); err != nil {
			return count, fmt.Errorf("schedule %s: %w", e.Name(), err)
		}
		count++
	}
	return count, nil
}

func parseSchedule(data []byte, decls []configstate.AppSettingDecl, configuredAgentID string) (cronstate.JobCreate, error) {
	var sf scheduleFile
	// Strict decode: an unknown key (for example delivery_recipient) fails loud instead of
	// being dropped, so an app author learns the field is not supported.
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&sf); err != nil {
		return cronstate.JobCreate{}, fmt.Errorf("%w: parse: %v", cronstate.ErrInvalidJob, err)
	}
	if f := strings.TrimSpace(sf.RequiresFeature); f != "" && !featureDeclared(f, decls) {
		return cronstate.JobCreate{}, fmt.Errorf("%w: requires_feature %q is not declared by any manifest setting", cronstate.ErrInvalidJob, f)
	}
	payload := "{}"
	if len(sf.Payload) > 0 {
		b, err := json.Marshal(sf.Payload)
		if err != nil {
			return cronstate.JobCreate{}, fmt.Errorf("%w: payload: %v", cronstate.ErrInvalidJob, err)
		}
		payload = string(b)
	}
	return cronstate.JobCreate{
		Name:              sf.Name,
		Description:       sf.Description,
		ScheduleKind:      sf.Kind,
		ScheduleExpr:      sf.Expr,
		ScheduleEveryMs:   sf.EveryMs,
		PayloadJSON:       payload,
		ConfiguredAgentID: configuredAgentID,
		CreatorAuthority:  core.AuthorityExternal,
		RequiresFeature:   strings.TrimSpace(sf.RequiresFeature),
	}, nil
}

func featureDeclared(feature string, decls []configstate.AppSettingDecl) bool {
	for _, d := range decls {
		if d.Feature == feature {
			return true
		}
	}
	return false
}
