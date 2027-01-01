package daemon

import (
	"context"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/testutil"
)

var routeDecls = []configstate.AppSettingDecl{
	{Key: settingModelRoute, Type: configstate.SettingTypeString, Description: "model route", Feature: "pm"},
	{Key: settingModelAcceptHosted, Type: configstate.SettingTypeBool, Description: "accept hosted", Feature: "pm"},
}

// An app that declares the settings but whose operator has set nothing must boot as today:
// "not set" is not "refused", so it must not become a constraint.
func TestReadDeclaredRoute_UnsetIsUndeclared(t *testing.T) {
	store := testutil.TempStore(t)
	got, err := readDeclaredRoute(context.Background(), store, nil, routeDecls)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Route != "" || got.AcceptHosted != nil {
		t.Fatalf("unset settings must stay undeclared, got %+v", got)
	}
}

// The operator's stored answers must reach the check exactly: accept_hosted=false is the value
// that keeps project data on the machine, so losing it would silently allow a hosted route.
func TestReadDeclaredRoute_ReadsOperatorValues(t *testing.T) {
	ctx := context.Background()
	store := testutil.TempStore(t)
	for i, v := range []string{"local/qwen", "false"} {
		if err := configstate.SetAppSetting(ctx, store, nil, routeDecls[i], v, "tester", "test"); err != nil {
			t.Fatalf("set %s: %v", routeDecls[i].Key, err)
		}
	}
	got, err := readDeclaredRoute(ctx, store, nil, routeDecls)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Route != "local/qwen" || got.AcceptHosted == nil || *got.AcceptHosted {
		t.Fatalf("want route local/qwen and accept_hosted=false, got route=%q accept=%v", got.Route, got.AcceptHosted)
	}
}

// Settings the app does not declare are not read, so another app's keys cannot constrain boot.
func TestReadDeclaredRoute_NoDeclsIsUnconstrained(t *testing.T) {
	got, err := readDeclaredRoute(context.Background(), testutil.TempStore(t), nil, nil)
	if err != nil || got.Route != "" || got.AcceptHosted != nil {
		t.Fatalf("no decls must be unconstrained, got %+v err=%v", got, err)
	}
}
