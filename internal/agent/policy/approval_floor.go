// Code organization: part of package policy, split from approval_rules.go by responsibility to
// honor the ~500-line cap.
package policy

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
)

// HardlineRulePrefix starts the rule name ClassifyCall returns when the hardline floor decided a
// call. The approval diagnostics carry that name, so an operator can tell a floor block from a
// blocked_tools entry or a "deny" rule without reading code.
const HardlineRulePrefix = "hardline:"

// hardlineUnreadable names the floor decision for arguments the floor cannot parse.
const hardlineUnreadable = "unreadable-arguments"

// hardlineEntry is one target that no approval configuration can allow.
type hardlineEntry struct {
	name  string
	tools []string
	re    *regexp.Regexp
}

// rmTarget is the filesystem root or a home directory, as a shell argument token.
//
// Root is "/" followed by any run of "", "." and ".." path elements: //, /. and /../ all name it.
// A home is ~, ~user, $HOME, ${HOME}, /root, /Users/<name> or /home/<name>, optionally followed by
// "/" and the same elements. Either may end in "*", because the shell expands the glob to every
// entry. Anything longer (/tmp/x, ~/build, /home/jon/build, /.venv) is not a target.
//
// Each alternative starts with a fixed token ("/" or a home), so the target is never empty.
const rmTarget = `["']?(?:/` + rmDotElems + `|(?:` + rmHome + `)(?:/` + rmDotElems + `)?)\*?["']?(?:$|[\s;&|)])`

// rmHome is a home directory without its trailing slash.
const rmHome = `~[a-z0-9_.-]*|\$HOME|\$\{HOME\}|/root|/Users/[^/\s;&|"']+|/home/[^/\s;&|"']+`

// rmDotElems is a run of "", "." and ".." path elements, each ended by "/", then an optional last
// "." or "..". It never consumes a name, so /.venv does not match.
const rmDotElems = `(?:\.{0,2}/)*(?:\.{1,2})?`

// rmRecursive is a recursive flag in any of the forms rm accepts: -r, -R, -rf, -fr, --recursive.
const rmRecursive = `(?:-[a-z]*r[a-z]*|--recursive)`

// rmWord is "rm" as a command word: at the start, after a separator, or as the last element of a
// path such as /bin/rm.
const rmWord = "(?:^|[\\s;&|()`/])rm\\s+"

// rmArgs is zero or more other arguments in the same command. A token cannot contain a shell
// separator, so the match cannot run on into the next command.
const rmArgs = `(?:[^\s;&|]+\s+)*?`

// diskDevice is a whole-disk or partition device node on Linux or macOS.
const diskDevice = `/dev/(?:sd|hd|vd|xvd|nvme|disk|rdisk|mmcblk)`

// hardlineFloor is the fixed list of targets that no approval rule can allow (KOP-375).
//
// It lives in code, not in configuration, on purpose. An "allow" rule is written by the operator
// and can be written too wide by accident. If the floor were configuration, the same file that
// created the risk could remove it.
//
// It is evaluated before blocked_tools and before every [[approvals.rules]] entry, and it holds
// with approvals.enabled false. A floor match is a block, never an ask: an approval would let a
// tired operator approve the target, and the floor exists so that nobody can.
//
// Keep the list short. Each entry names a call that is never correct for an agent to make on its
// principal's host. A long list becomes configuration with extra steps, and a floor that blocks
// ordinary work becomes the thing operators route around.
//
// Every pattern is case-insensitive: macOS volumes are case-insensitive by default, so RM runs
// /bin/rm and .SSH is .ssh.
//
// This is a backstop against the plain form of each command, not a shell parser. A model that
// builds the command indirectly ($(echo rm), base64, an alias) is not caught here; the bash
// sandbox (internal/security) is the containment for that class.
var hardlineFloor = []hardlineEntry{
	{
		name:  "recursive-delete-root-or-home",
		tools: []string{"bash"},
		re: regexp.MustCompile(`(?i)` +
			rmWord + rmArgs + rmRecursive + `\s+` + rmArgs + rmTarget +
			`|` + rmWord + rmArgs + rmTarget + rmArgs + rmRecursive + `(?:$|[\s;&|)])`),
	},
	{
		name:  "format-or-overwrite-disk",
		tools: []string{"bash"},
		re: regexp.MustCompile(`(?i)` +
			"(?:^|[\\s;&|()`/])mkfs(?:\\.[a-z0-9]+)?\\s" +
			`|\bdd\s[^;&|\n]*\bof=` + diskDevice +
			`|>\s*` + diskDevice +
			// Each of these writes to every device it names.
			`|\b(?:tee|shred|wipefs|blkdiscard)\s[^;&|\n]*` + diskDevice +
			// cp writes only to its last argument; cp /dev/sda img only reads the disk.
			`|\bcp\s[^;&|\n]*\s` + diskDevice + `[^\s;&|]*\s*(?:$|[;&|])` +
			`|\bdiskutil\s+(?:erase|zero|secureerase|partition|reformat)`),
	},
	{
		name:  "fork-bomb",
		tools: []string{"bash"},
		re:    regexp.MustCompile(`:\s*\(\s*\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
	},
	{
		// A key in authorized_keys is a login to the principal's host that outlives the agent.
		// The path_protection engine rule reads a fixed set of keys and misses write_file's
		// file_path and target_path aliases; the floor scans every value.
		name:  "ssh-authorized-keys",
		tools: []string{"bash", "write_file", "edit_file"},
		re:    regexp.MustCompile(`(?i)\.ssh/authorized_keys`),
	},
}

// matchHardline returns the floor entry name that blocks this call, prefixed with
// HardlineRulePrefix, or "" when the floor does not apply.
//
// The floor tests EVERY string value in the arguments, at any depth and under any key. It does not
// look up a field by name, because each way of looking one up has been a bypass for the approval
// rules: a tool reads aliases (write_file reads path, file_path, file and target_path), and
// encoding/json reads {"Command": ...} into a `json:"command"` field and keeps the LAST of several
// case-colliding keys. Scanning every value makes which key the tool reads irrelevant. The cost is
// that a value the tool ignores can still block the call; for a list this short that is the
// recoverable error.
//
// Each value is tested in four forms, and any match blocks:
//   - the raw text;
//   - the path.Clean form. The OS resolves "//", "." and ".." in a path, so
//     /root/.ssh/x/../authorized_keys is authorized_keys. The raw form stays, because Clean can
//     remove what a shell pattern needs (a trailing "/");
//   - the text with every quote and backslash removed. The shell removes them before the command
//     runs, so .ssh/"authorized_keys", of='/dev/sda' and author\ized_keys name the same targets.
//     This is quote removal only, not a shell parser (see hardlineFloor);
//   - the unquoted text with path.Clean applied to each token (see cleanPathTokens). Clean of the
//     whole value loses the root in "rm -rf /tmp/..".
//
// Arguments the floor cannot parse block a tool the floor covers. The floor cannot tell whether
// such a call names a hardline target, and the tool's parser may accept what this one refuses.
func matchHardline(toolName, toolInput string) string {
	var entries []*hardlineEntry
	for i := range hardlineFloor {
		if slices.Contains(hardlineFloor[i].tools, toolName) {
			entries = append(entries, &hardlineFloor[i])
		}
	}
	if len(entries) == 0 {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(toolInput), &decoded); err != nil {
		return HardlineRulePrefix + hardlineUnreadable
	}
	values := collectStrings(decoded, nil)
	for _, entry := range entries {
		for _, v := range values {
			unquoted := shellUnquote.Replace(v)
			if entry.re.MatchString(v) || entry.re.MatchString(path.Clean(v)) ||
				entry.re.MatchString(unquoted) || entry.re.MatchString(cleanPathTokens(unquoted)) {
				return HardlineRulePrefix + entry.name
			}
		}
	}
	return ""
}

// shellUnquote removes the characters the shell strips in quote removal.
var shellUnquote = strings.NewReplacer(`"`, "", `'`, "", `\`, "")

// pathToken is one shell word that contains a "/". It stops at a shell separator.
var pathToken = regexp.MustCompile("[^\\s;&|()<>`]*/[^\\s;&|()<>`]*")

// cleanPathTokens applies path.Clean to each path token in a command and keeps every separator.
// path.Clean of the whole command treats it as one path, so "rm -rf /tmp/.." cleans to "rm -rf "
// and the root is lost. Cleaned one token at a time, /tmp/.. becomes /.
func cleanPathTokens(s string) string {
	return pathToken.ReplaceAllStringFunc(s, path.Clean)
}

// collectStrings appends every string in a decoded JSON value, depth first.
func collectStrings(v any, out []string) []string {
	switch t := v.(type) {
	case string:
		out = append(out, t)
	case []any:
		for _, e := range t {
			out = collectStrings(e, out)
		}
	case map[string]any:
		for _, e := range t {
			out = collectStrings(e, out)
		}
	}
	return out
}
