package admin

import (
	"strings"
	"testing"
)

func TestMetricsCapacityCmd_LocalConfigOnly(t *testing.T) {
	withAdminModelsConfig(t)

	out := captureAdminStdout(t, func() {
		if err := metricsCapacityCmd.RunE(metricsCapacityCmd, nil); err != nil {
			t.Fatalf("metrics capacity local config: %v", err)
		}
	})
	for _, want := range []string{
		`"source": "local_config_only"`,
		`"live_health": "not_claimed"`,
		`"live_usage": "unavailable_without_runtime_telemetry"`,
		`"name": "deepseek"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("metrics capacity output missing %q:\n%s", want, out)
		}
	}
}
