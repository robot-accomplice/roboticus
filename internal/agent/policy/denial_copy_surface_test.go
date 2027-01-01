package policy

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestFormatDeniedToolResultForChannel_RemediesMatchSurface(t *testing.T) {
	dec := DecisionResult{
		Allowed: false,
		Rule:    "authority",
		Reason:  "caution tools require peer authority",
	}

	cases := []struct {
		name    string
		channel string
		claim   *core.SecurityClaim
		want    string
		forbid  string
	}{
		{
			name:    "telegram channel suggests channel allowlist",
			channel: "telegram",
			want:    "allowed_chat_ids",
			forbid:  "server.api_key",
		},
		{
			name:    "api channel without api_key source still suggests api remedies",
			channel: "api",
			claim:   &core.SecurityClaim{Authority: core.AuthorityExternal, Sources: []core.ClaimSource{core.ClaimSourceAnonymous}},
			want:    "security.api_authority",
			forbid:  "allowed_chat_ids",
		},
		{
			name:    "cron surface suggests creator authority",
			channel: "cron",
			want:    "creator authority",
			forbid:  "allowed_chat_ids",
		},
		{
			name:    "ambient/listen surface suggests voice/ambient remedy",
			channel: "listen",
			want:    "ambient or voice",
			forbid:  "allowed_chat_ids",
		},
		{
			name:    "unknown surface admits no surface-specific remedy",
			channel: "custom_bridge",
			want:    "No surface-specific remedy is known",
			forbid:  "allowed_chat_ids",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := FormatDeniedToolResult("http_fetch", tc.channel, dec, core.AuthorityExternal, tc.claim)
			if !strings.Contains(out, tc.want) {
				t.Fatalf("surface %q output missing %q:\n%s", tc.channel, tc.want, out)
			}
			if tc.forbid != "" && strings.Contains(out, tc.forbid) {
				t.Fatalf("surface %q output must not mention %q:\n%s", tc.channel, tc.forbid, out)
			}
		})
	}
}
