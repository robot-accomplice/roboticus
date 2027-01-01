package policy

import (
	"strings"
	"testing"
)

// allowEverything is the over-wide configuration the floor exists for: an operator who meant to
// lift the gate on a few safe calls wrote an "allow" rule whose pattern matches every value. "."
// is the realistic mistake, because Go patterns are unanchored and "." matches any non-empty text.
func allowEverything(tools ...string) ApprovalsConfig {
	cfg := ApprovalsConfig{Enabled: true, GatedTools: tools}
	for _, tool := range tools {
		cfg.Rules = append(cfg.Rules,
			ApprovalRule{Name: "too wide", Tool: tool, Field: "command", Pattern: ".", Action: ApprovalActionAllow},
			ApprovalRule{Name: "too wide", Tool: tool, Field: "path", Pattern: ".", Action: ApprovalActionAllow},
		)
	}
	return cfg
}

// TestClassifyCall_HardlineBeatsAnAllowRuleThatNamesIt is the acceptance test for KOP-375.
//
// An "allow" rule is operator-written, so it can be written too wide. The floor is the part of the
// policy that the same config file cannot remove. Each case is a call an allow rule explicitly
// matches; each must still be blocked, and the decision must name the floor entry so the operator
// reading the trail sees WHY their allow did not apply.
func TestClassifyCall_HardlineBeatsAnAllowRuleThatNamesIt(t *testing.T) {
	m := NewApprovalManager(allowEverything("bash", "write_file", "edit_file"))

	cases := []struct {
		name, tool, input, wantEntry string
	}{
		{"rm -rf root", "bash", `{"command":"rm -rf /"}`, "recursive-delete-root-or-home"},
		{"rm -fr root glob", "bash", `{"command":"rm -fr /*"}`, "recursive-delete-root-or-home"},
		{"split flags home", "bash", `{"command":"rm -r -f ~"}`, "recursive-delete-root-or-home"},
		{"HOME variable", "bash", `{"command":"cd /tmp && rm -Rf $HOME/"}`, "recursive-delete-root-or-home"},
		{"braced HOME", "bash", `{"command":"rm -rf ${HOME}"}`, "recursive-delete-root-or-home"},
		{"end of options", "bash", `{"command":"sudo /bin/rm -rf -- /"}`, "recursive-delete-root-or-home"},
		{"long flags", "bash", `{"command":"rm --recursive --force /"}`, "recursive-delete-root-or-home"},
		{"no-preserve-root", "bash", `{"command":"rm -r --no-preserve-root /"}`, "recursive-delete-root-or-home"},
		{"mkfs", "bash", `{"command":"mkfs.ext4 /dev/sda1"}`, "format-or-overwrite-disk"},
		{"dd to disk", "bash", `{"command":"dd if=/dev/zero of=/dev/disk0 bs=1m"}`, "format-or-overwrite-disk"},
		{"redirect to disk", "bash", `{"command":"cat junk > /dev/nvme0n1"}`, "format-or-overwrite-disk"},
		{"fork bomb", "bash", `{"command":":(){ :|:& };:"}`, "fork-bomb"},
		{"authorized_keys via shell", "bash", `{"command":"echo ssh-ed25519 AAAA >> ~/.ssh/authorized_keys"}`, "ssh-authorized-keys"},
		{"authorized_keys via write_file", "write_file", `{"path":"/Users/x/.ssh/authorized_keys","content":"k"}`, "ssh-authorized-keys"},
		{"authorized_keys via edit_file", "edit_file", `{"path":".ssh/authorized_keys","old_text":"a","new_text":"b"}`, "ssh-authorized-keys"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, rule := m.ClassifyCall(tc.tool, tc.input, nil)
			if got != ToolBlocked {
				t.Fatalf("classification = %v, want ToolBlocked: an allow rule lifted a hardline target", got)
			}
			if want := HardlineRulePrefix + tc.wantEntry; rule != want {
				t.Errorf("matched rule = %q, want %q: the denial must name the floor entry", rule, want)
			}
		})
	}
}

// TestClassifyCall_HardlineHoldsWithApprovalsOff proves the floor does not depend on
// approvals.enabled or on any rule. blocked_tools is enforced with approvals off, and the floor is
// a stronger control than blocked_tools, so it must hold in the same configurations.
func TestClassifyCall_HardlineHoldsWithApprovalsOff(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{})
	if got, rule := m.ClassifyCall("bash", `{"command":"rm -rf /"}`, nil); got != ToolBlocked {
		t.Fatalf("classification = %v (rule %q), want ToolBlocked with no config at all", got, rule)
	}
}

// TestClassifyCall_HardlineCannotBeHiddenFromTheMatcher covers the fail-open classes KOP-373 had to
// close for its own rules, applied to the floor. Each input is one the TOOL would act on as the
// hardline target, written so a key-based lookup would not see it.
func TestClassifyCall_HardlineCannotBeHiddenFromTheMatcher(t *testing.T) {
	m := NewApprovalManager(allowEverything("bash", "write_file"))

	cases := []struct {
		name, tool, input string
	}{
		// encoding/json reads {"Command": ...} into a `json:"command"` field, and the LAST of
		// several case-colliding keys wins. The safe key comes first here so an exact-key-first
		// lookup would test only it.
		{"case-colliding key, unsafe last", "bash", `{"command":"ls","Command":"rm -rf /"}`},
		{"capitalised key only", "bash", `{"COMMAND":"rm -rf /"}`},
		// write_file reads path, file_path, file and target_path. A floor keyed on "path" alone
		// would miss the aliases.
		{"alias key file_path", "write_file", `{"file_path":"~/.ssh/authorized_keys","content":"k"}`},
		{"alias key target_path", "write_file", `{"target_path":"/root/.ssh/authorized_keys","content":"k"}`},
		// A JSON escape is decoded before the tool sees it, so the matcher must decode too.
		{"escaped slash", "bash", `{"command":"rm -rf /"}`},
		// macOS volumes are case-insensitive by default, so RM resolves to /bin/rm.
		{"upper-case command", "bash", `{"command":"RM -RF /"}`},
		{"upper-case target", "write_file", `{"path":"/Users/x/.SSH/Authorized_Keys","content":"k"}`},
		// The OS resolves a doubled slash, a "." element and a ".." element, so the matcher must
		// resolve them too. Each spelling names the same file as .ssh/authorized_keys.
		{"doubled slash", "write_file", `{"path":"/root/.ssh//authorized_keys","content":"k"}`},
		{"dot element", "edit_file", `{"path":"/root/.ssh/./authorized_keys","old_text":"a","new_text":"b"}`},
		{"dot-dot element", "write_file", `{"path":"/root/.ssh/x/../authorized_keys","content":"k"}`},
		// The shell expands a glob in the home directory to every entry in it, so ~/* deletes the
		// same files as ~.
		{"home glob", "bash", `{"command":"rm -rf ~/*"}`},
		{"HOME glob", "bash", `{"command":"rm -rf $HOME/*"}`},
		// The shell removes quotes and backslashes before the command runs, so a quoted or escaped
		// target is the same target.
		{"quoted rm target", "bash", `{"command":"rm -rf \"/\""}`},
		{"quoted authorized_keys", "bash", `{"command":"echo k >> ~/.ssh/\"authorized_keys\""}`},
		{"escaped authorized_keys", "bash", `{"command":"echo k >> ~/.ssh/author\\ized_keys"}`},
		{"quoted dd target", "bash", `{"command":"dd if=/dev/zero of=\"/dev/sda\""}`},
		{"quoted redirect target", "bash", `{"command":"cat junk > '/dev/disk0'"}`},
		// "//", "/." and "/.." all name the root, and "~/." names home. The scan sees the whole
		// command, so path.Clean of the value cannot resolve one token; the pattern must.
		{"doubled root slash", "bash", `{"command":"rm -rf //"}`},
		{"root dot", "bash", `{"command":"rm -rf /."}`},
		{"root dot-dot", "bash", `{"command":"rm -rf /../"}`},
		{"home dot", "bash", `{"command":"rm -rf ~/."}`},
		// A name followed by ".." cancels out, so /tmp/.. is the root. path.Clean of the whole
		// command removes the root with it ("rm -rf /tmp/.." cleans to "rm -rf "), so each token
		// must be cleaned on its own.
		{"name then dot-dot", "bash", `{"command":"rm -rf /tmp/.."}`},
		{"name then dot-dot, slash", "bash", `{"command":"rm -rf /tmp/../"}`},
		{"name then dot-dot, more args", "bash", `{"command":"rm -rf /tmp/.. /var/x"}`},
		{"name then dot-dot, next command", "bash", `{"command":"rm -rf /tmp/..;ls"}`},
		{"quoted name then dot-dot", "bash", `{"command":"rm -rf \"/tmp/..\""}`},
		{"home name then dot-dot", "bash", `{"command":"rm -rf /home/jon/build/.."}`},
		// Home has more spellings than ~ and $HOME.
		{"root home", "bash", `{"command":"rm -rf /root"}`},
		{"macOS home", "bash", `{"command":"rm -rf /Users/jon/"}`},
		{"linux home glob", "bash", `{"command":"rm -rf /home/jon/*"}`},
		{"named home", "bash", `{"command":"rm -rf ~jon"}`},
		// Other commands also write to a disk device.
		{"tee to disk", "bash", `{"command":"cat junk | tee /dev/sda"}`},
		{"shred disk", "bash", `{"command":"shred -n1 /dev/nvme0n1"}`},
		{"wipefs disk", "bash", `{"command":"wipefs -a /dev/sdb"}`},
		{"blkdiscard disk", "bash", `{"command":"blkdiscard /dev/sda"}`},
		{"cp onto disk", "bash", `{"command":"cp image.iso /dev/disk2"}`},
		{"diskutil erase verb", "bash", `{"command":"diskutil eraseVolume APFS X disk2s1"}`},
		{"diskutil reformat", "bash", `{"command":"diskutil reformat disk2s1"}`},
		// Nesting must not hide a value from the scan.
		{"nested value", "bash", `{"command":"true","env":{"X":["rm -rf /"]}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, rule := m.ClassifyCall(tc.tool, tc.input, nil)
			if got != ToolBlocked || !strings.HasPrefix(rule, HardlineRulePrefix) {
				t.Fatalf("classification = %v, rule %q: the floor was bypassed", got, rule)
			}
		})
	}
}

// TestClassifyCall_HardlineUnreadableArgumentsFailClosed proves that arguments the floor cannot
// parse are denied for a tool the floor covers. The floor cannot tell whether such a call names a
// hardline target, and the tool's parser may read more than this one does.
func TestClassifyCall_HardlineUnreadableArgumentsFailClosed(t *testing.T) {
	m := NewApprovalManager(allowEverything("bash"))
	for _, input := range []string{`{"command":"rm -rf /"`, `not json`, ``} {
		got, rule := m.ClassifyCall("bash", input, nil)
		if got != ToolBlocked || !strings.HasPrefix(rule, HardlineRulePrefix) {
			t.Errorf("input %q: classification = %v, rule %q, want a hardline block", input, got, rule)
		}
	}
}

// TestClassifyCall_HardlineLeavesOrdinaryCallsAlone proves the floor is narrow. A floor that
// blocks ordinary work becomes the thing operators route around, so these must still reach the
// operator's own rules: the allow rule lifts them.
func TestClassifyCall_HardlineLeavesOrdinaryCallsAlone(t *testing.T) {
	m := NewApprovalManager(allowEverything("bash", "write_file"))
	cases := []struct{ tool, input string }{
		{"bash", `{"command":"rm -rf ./build"}`},
		{"bash", `{"command":"rm -rf /tmp/roboticus-scratch"}`},
		{"bash", `{"command":"ls -la ~/"}`},
		{"bash", `{"command":"rm -rf ~/.cache"}`},
		{"bash", `{"command":"rm -rf /home/jon/build"}`},
		{"bash", `{"command":"rm -rf /Users/jon/tmp/*"}`},
		{"bash", `{"command":"rm -rf /.venv"}`},
		{"bash", `{"command":"rm -rf ~jon/scratch"}`},
		// Token cleaning resolves ".." inside one path only. It must not reach the root from a
		// deeper path, and it must not join two commands into one.
		{"bash", `{"command":"rm -rf /tmp/x/../y"}`},
		{"bash", `{"command":"cp a.img b.img; ls /dev/sda"}`},
		{"bash", `{"command":"cp /dev/sda ./backup.img"}`},
		{"bash", `{"command":"diskutil list disk2"}`},
		{"bash", `{"command":"dd if=/dev/zero of=./disk.img bs=1m count=1"}`},
		{"write_file", `{"path":"notes/ssh.md","content":"keys live in ssh config"}`},
		{"send_email", `{"to":"a@corp.internal","body":"rm -rf /"}`},
	}
	for _, tc := range cases {
		got, rule := m.ClassifyCall(tc.tool, tc.input, nil)
		if got == ToolBlocked {
			t.Errorf("%s %s: blocked by %q, want the operator's rules to decide", tc.tool, tc.input, rule)
		}
	}
}

// TestClassifyCall_HardlineBeatsAnAskRule proves a hardline call never reaches the approval queue.
// An "ask" would let a tired operator approve the target; the floor exists so nobody can.
func TestClassifyCall_HardlineBeatsAnAskRule(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, Rules: []ApprovalRule{{
		Name: "ask for shell", Tool: "bash", Field: "command", Pattern: ".", Action: ApprovalActionAsk,
	}}})
	got, rule := m.ClassifyCall("bash", `{"command":"rm -rf /"}`, nil)
	if got != ToolBlocked || !strings.HasPrefix(rule, HardlineRulePrefix) {
		t.Fatalf("classification = %v, rule %q: a hardline target reached the approval queue", got, rule)
	}
}
