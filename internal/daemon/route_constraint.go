package daemon

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/appstate"
	"roboticus/internal/configstate"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
)

// App setting keys through which an installed app's operator declares the model route (PM-R74).
const (
	settingModelRoute        = "model.route"
	settingModelAcceptHosted = "model.accept_hosted"
)

// enforceDeclaredRoute refuses boot when the resolved model route breaks the route the operator
// declared for the installed app. Unlike preflightPrimaryModel this is not advisory: a hosted route
// the operator refused would send project data off the machine on the first turn.
func (b *daemonBuilder) enforceDeclaredRoute() error {
	decls, err := appstate.LoadInstalledSettings(b.cfg)
	if err != nil {
		return fmt.Errorf("load installed app settings: %w", err)
	}
	decl, err := readDeclaredRoute(context.Background(), b.store, b.ks, decls)
	if err != nil {
		return err
	}
	if err := llm.CheckDeclaredRoute(decl, b.llmSvc.Primary(), b.llmSvc.Fallbacks(), b.llmSvc.RouteIsLocal); err != nil {
		return err
	}
	b.llmSvc.SetDeclaredRoute(decl)
	return nil
}

// readDeclaredRoute reads the declared route settings. A setting the app does not declare, or that
// the operator has not set, stays undeclared and puts no constraint on the route.
func readDeclaredRoute(ctx context.Context, store *db.Store, ks *keystore.Keystore, decls []configstate.AppSettingDecl) (llm.DeclaredRoute, error) {
	var route llm.DeclaredRoute
	for _, d := range decls {
		if d.Key != settingModelRoute && d.Key != settingModelAcceptHosted {
			continue
		}
		value, set, err := configstate.AppSettingValue(ctx, store, ks, d)
		if err != nil {
			return llm.DeclaredRoute{}, err
		}
		if !set {
			continue
		}
		if d.Key == settingModelRoute {
			route.Route = strings.TrimSpace(value)
			continue
		}
		accept, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return llm.DeclaredRoute{}, fmt.Errorf("setting %q must be true or false, got %q", d.Key, value)
		}
		route.AcceptHosted = &accept
	}
	return route, nil
}
