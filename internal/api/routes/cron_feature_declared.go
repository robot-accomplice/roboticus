package routes

import (
	"context"
	"errors"
	"fmt"

	"roboticus/internal/configstate"
	"roboticus/internal/cronstate"
	"roboticus/internal/schedule"
)

// CheckCronFeatureDeclared refuses a requires_feature that no installed app manifest declares, so
// a typo or a missing app is caught at create time instead of leaving a job that can never run.
// An empty feature is always fine. A refusal wraps cronstate.ErrInvalidJob (REST 400, WS
// invalid_request) and names the feature. Any other gate error is returned unchanged.
func CheckCronFeatureDeclared(ctx context.Context, gate schedule.FeatureGate, feature string) error {
	if feature == "" {
		return nil
	}
	if gate == nil {
		return fmt.Errorf("%w: requires_feature %q cannot be checked because no feature gate is wired", cronstate.ErrInvalidJob, feature)
	}
	if _, err := gate.FeatureReady(ctx, feature); err != nil {
		if errors.Is(err, configstate.ErrUndeclaredFeature) {
			return fmt.Errorf("%w: requires_feature %q is not declared by any installed app setting", cronstate.ErrInvalidJob, feature)
		}
		return err
	}
	return nil
}
