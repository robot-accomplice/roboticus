// Code organization: part of package daemon, split from approval_notify.go by responsibility
// (which notice routes can decide an approval, KOP-310) to honor the ~500-line cap.
package daemon

import (
	"sort"
	"strings"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// anyRouteCanDecide reports whether at least one route reaches a channel where the operator can
// decide the request.
func anyRouteCanDecide(routes []operatorRoute) bool {
	for _, r := range routes {
		if core.ChannelCanDecideApproval(r.platform) {
			return true
		}
	}
	return false
}

// decidingPlatforms lists, once each and in order, the platforms of the routes that can decide.
func decidingPlatforms(routes []operatorRoute) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range routes {
		if core.ChannelCanDecideApproval(r.platform) && !seen[r.platform] {
			seen[r.platform] = true
			out = append(out, r.platform)
		}
	}
	sort.Strings(out)
	return out
}

// approvalNoticeOnlyText is the notice for a channel that cannot decide (email). It names the call
// and says where the question was asked. It offers no answer, so no reply to it can look like one.
func approvalNoticeOnlyText(req policy.ApprovalRequest, describe func(string) tools.ApprovalDescriber, reader string, deciders []string) string {
	var b strings.Builder
	b.WriteString(approvalCallText(req, describe, reader))
	b.WriteString("\n\nI do not take approvals by email. ")
	b.WriteString("I asked you on " + strings.Join(deciders, " and ") + ". Answer me there.")
	return b.String()
}
