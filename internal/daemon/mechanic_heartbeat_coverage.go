// mechanic_heartbeat_coverage.go declares which maintenance-heartbeat hook runs each reportable
// mechanic domain, and is the source the hooks BUILD their domain lists from.
//
// WHY THIS EXISTS:
//
// The mechanic is meant to be all-seeing. A domain that only runs when an operator happens to type
// `roboticus mechanic check` is not all-seeing; for a long-lived daemon whose operator never touches
// the CLI, it does not run at all. That is what happened to the scratchpad domain (KOP-115 (#349)): fully
// implemented, wired into the CLI, listed in ReportableDomains, and invoked by nothing in the daemon.
// Its own maintenance-pass distiller -- d.maintenanceScratchpadDistiller, whose doc comment says it
// exists "for the daemon's maintenance pass" -- had zero references outside its definition.
//
// Nothing failed when that shipped, because "is this domain reachable from the heartbeat?" was not a
// question anything asked. Adding a seventh report hook and calling it done would leave the same
// silence in place for the eighth domain.
//
// So the relationship is DECLARED here and CONSUMED at runtime: heartbeatDomains says which hook runs
// each domain, the hooks call domainsFor to build the list they actually pass to RunMechanic, and the
// gate in mechanic_heartbeat_coverage_test.go fails if any ReportableDomains entry is missing. A new
// domain cannot ship daemon-invisible without someone deleting a line from this file on purpose.
//
// This is the same shape as the retention registry, the mechanic coverage registry, and the content
// boundary registry: enumerate reality, require every entry classified, and make the runtime read the
// enumeration so it cannot become a parallel list that quietly drifts.
package daemon

import (
	"sort"

	"roboticus/internal/mechanic"
)

// Heartbeat hook names. Constants rather than string literals because they appear in three places --
// the registry, the hook that reads it, and the gate -- and a typo in any one of them would silently
// yield an empty domain list, which is exactly the failure being prevented.
const (
	hookAutonomicReport         = "AutonomicReport"
	hookConfigRepairsReport     = "ConfigRepairsReport"
	hookWorkspaceDetritusReport = "WorkspaceDetritusReport"
	hookPluginsSkillsReport     = "PluginsSkillsReport"
	hookSecurityFindingsReport  = "SecurityFindingsReport"
	hookDiskReclaimReport       = "DiskReclaimReport"
	hookScratchpadReport        = "ScratchpadReport"
)

// heartbeatDomains maps each reportable mechanic domain to the maintenance-heartbeat hook that runs
// it. Several domains share the autonomic hook: they are cheap, read-only, and evaluated in one
// RunMechanic pass rather than one pass each, which matters on a contended database.
var heartbeatDomains = map[string]string{
	mechanic.DomainConfig:        hookConfigRepairsReport,
	mechanic.DomainWorkspace:     hookWorkspaceDetritusReport,
	mechanic.DomainPluginsSkills: hookPluginsSkillsReport,
	mechanic.DomainSecurity:      hookSecurityFindingsReport,
	mechanic.DomainDisk:          hookDiskReclaimReport,
	mechanic.DomainAutonomic:     hookAutonomicReport,
	// Capability rides the autonomic hook: another read-only, propose-only detector, and one
	// RunMechanic pass over the group is one less round trip on a contended database.
	mechanic.DomainCapability: hookAutonomicReport,
	mechanic.DomainToolBloat:  hookAutonomicReport,
	mechanic.DomainModelFit:   hookAutonomicReport,
	mechanic.DomainWiring:     hookAutonomicReport,
	// Loops reports recurring work that runs without producing. It rides the same report hook as
	// wiring and capability: all three are read-only diagnosis whose value is being SEEN, and a
	// finding nobody surfaces is the failure they exist to prevent.
	mechanic.DomainLoops:      hookAutonomicReport,
	mechanic.DomainScratchpad: hookScratchpadReport,
	// The drift domain is TierAutoApply, so unlike its propose-only sibling the heartbeat pass
	// actually REPAIRS: an orphaned pad is archived without waiting for anyone. It rides the same
	// hook because it answers the same operator question -- is the pad lifecycle healthy -- and one
	// RunMechanic pass over both is one less round trip on a contended database.
	mechanic.DomainScratchpadDrift: hookScratchpadReport,
}

// domainsFor returns the domains a hook must pass to RunMechanic, sorted so the pass is deterministic.
// The hooks call this instead of writing their own literal slice, which is what makes the registry the
// operative source rather than documentation that agrees with the code until it doesn't.
func domainsFor(hook string) []string {
	var out []string
	for domain, h := range heartbeatDomains {
		if h == hook {
			out = append(out, domain)
		}
	}
	sort.Strings(out)
	return out
}
