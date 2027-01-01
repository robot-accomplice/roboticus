package daemon

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strings"
	"testing"

	"roboticus/internal/mechanic"
	"roboticus/internal/schedule"
)

// THE GATE. Every reportable mechanic domain must be reachable from the daemon's maintenance
// heartbeat.
//
// The mechanic is meant to be all-seeing, and a domain that runs only when someone types
// `roboticus mechanic check` is not. For a long-lived daemon whose operator never touches the CLI it
// does not run at all -- which is precisely what the scratchpad domain did (KOP-115 (#349)) for the whole of
// its existence: implemented, CLI-wired, listed in ReportableDomains, invoked by nothing in the
// daemon, with its own purpose-built maintenance distiller sitting at zero references.
//
// Nothing failed when that shipped because nothing asked this question. Now something does.
func TestMechanicHeartbeat_EveryReportableDomainIsReachable(t *testing.T) {
	var unreachable []string
	for _, domain := range mechanic.ReportableDomains() {
		hook, ok := heartbeatDomains[domain]
		if !ok || strings.TrimSpace(hook) == "" {
			unreachable = append(unreachable, domain)
		}
	}
	sort.Strings(unreachable)
	if len(unreachable) > 0 {
		t.Errorf("these mechanic domains are not reachable from the maintenance heartbeat: %s\n\n"+
			"A domain reachable only from the CLI does not run for an operator who never types the CLI\n"+
			"command, which is the whole population the daemon exists to serve. Either add a heartbeat\n"+
			"hook and register it in heartbeatDomains, or remove the domain from ReportableDomains.",
			strings.Join(unreachable, ", "))
	}
}

// A registry entry naming a domain that no longer exists inflates apparent coverage, and a renamed
// domain would show as unreachable above while its stale entry still claimed to cover something.
func TestMechanicHeartbeat_NoStaleDomainEntries(t *testing.T) {
	resolved := map[string]bool{}
	for _, d := range mechanic.ReportableDomains() {
		resolved[d] = true
	}
	var stale []string
	for domain := range heartbeatDomains {
		if !resolved[domain] {
			stale = append(stale, domain)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("heartbeatDomains names domains that are not reportable: %s", strings.Join(stale, ", "))
	}
}

// Every hook named in the registry must be a real field on the maintenance task, and every one of
// those fields must actually be assigned when the heartbeat is constructed.
//
// This is the half that makes the registry more than a comment. Declaring that ScratchpadReport runs
// the scratchpad domain means nothing if newMaintenanceHeartbeat never sets ScratchpadReport -- which
// is the exact shape of the defect being fixed, one level up. The field list is read from the
// schedule package's own type and the assignments from this package's source, so neither side is a
// list someone has to remember to update.
func TestMechanicHeartbeat_EveryRegisteredHookIsAFieldAndIsAssigned(t *testing.T) {
	assigned := assignedMaintenanceHookFields(t)

	var missing []string
	for domain, hook := range heartbeatDomains {
		if !fieldExistsOnMaintenanceTask(hook) {
			missing = append(missing, hook+" (for "+domain+"): not a field on schedule.MaintenanceLoopTask")
			continue
		}
		if !assigned[hook] {
			missing = append(missing, hook+" (for "+domain+"): field exists but newMaintenanceHeartbeat never assigns it")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("registered heartbeat hooks that do not actually run:\n  %s\n\n"+
			"A registry entry that names an unassigned field reports coverage the daemon does not have.",
			strings.Join(missing, "\n  "))
	}
}

// fieldExistsOnMaintenanceTask checks the hook name against the real struct via a zero value, so the
// check tracks the type rather than a copy of its field names.
func fieldExistsOnMaintenanceTask(hook string) bool {
	_, ok := maintenanceTaskFieldNames()[hook]
	return ok
}

func maintenanceTaskFieldNames() map[string]struct{} {
	names := map[string]struct{}{}
	t := reflect.TypeOf(schedule.MaintenanceLoopTask{})
	for i := 0; i < t.NumField(); i++ {
		names[t.Field(i).Name] = struct{}{}
	}
	return names
}

// assignedMaintenanceHookFields parses this package for the composite literal that builds the
// maintenance task and reports which hook fields it assigns.
func assignedMaintenanceHookFields(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "daemon_heartbeats.go", nil, 0)
	if err != nil {
		t.Fatalf("parse daemon_heartbeats.go: %v", err)
	}
	assigned := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "MaintenanceLoopTask" {
			return true
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if key, ok := kv.Key.(*ast.Ident); ok {
				assigned[key.Name] = true
			}
		}
		return true
	})
	if len(assigned) == 0 {
		t.Fatal("found no schedule.MaintenanceLoopTask literal in daemon_heartbeats.go; the gate cannot verify anything")
	}
	return assigned
}

// domainsFor is what the hooks pass to RunMechanic, so an empty result is a silently disabled hook:
// RunMechanic with no domains runs nothing and reports no error.
func TestMechanicHeartbeat_EveryHookResolvesToAtLeastOneDomain(t *testing.T) {
	hooks := map[string]bool{}
	for _, h := range heartbeatDomains {
		hooks[h] = true
	}
	for hook := range hooks {
		if got := domainsFor(hook); len(got) == 0 {
			t.Errorf("domainsFor(%q) is empty: the hook would run no domains and report no error", hook)
		}
	}
	// A hook name that is not registered must resolve to nothing rather than to a default set: a
	// typo at a call site has to produce a visible empty pass, not a plausible-looking wrong one.
	if got := domainsFor("NoSuchReport"); len(got) != 0 {
		t.Errorf("an unregistered hook resolved to %v; it must resolve to nothing", got)
	}
}
