// Code organization: part of package tools, split from semantics.go (~500-line cap):
// replay fingerprinting and read-only/execution-progress classification helpers.
package tools

import (
	"encoding/json"
	"strings"

	"roboticus/internal/pathargs"
)


type ReplayFingerprint struct {
	Key      string
	Resource string
}

// ReplayFingerprintForCall resolves the protected resource/effect identity for
// a tool call. The loop uses this instead of raw argument equality when
// deciding whether a successful side effect may be replayed inside the same
// turn.
func ReplayFingerprintForCall(name, normalizedArgs string) ReplayFingerprint {
	key, resource := replayFingerprintKeyForOperation(OperationClassForName(name), normalizedArgs, nil)
	if key == "" {
		key = strings.TrimSpace(strings.ToLower(name)) + ":" + canonicalArgumentShape(normalizedArgs)
	}
	return ReplayFingerprint{Key: key, Resource: resource}
}

// ReplayFingerprintForResult resolves the authoritative protected
// resource/effect identity after a successful tool execution. Typed artifact
// proof, when present, outranks call arguments.
func ReplayFingerprintForResult(name, normalizedArgs string, metadata json.RawMessage) ReplayFingerprint {
	if proof, ok := ParseArtifactProof(metadata); ok {
		path := strings.TrimSpace(strings.ToLower(proof.Path))
		if path != "" {
			hash := strings.TrimSpace(proof.ContentSHA256)
			if hash == "" {
				hash = artifactWriteContentHash(normalizedArgs)
			}
			key := string(OperationArtifactWrite) + ":" + path
			if hash != "" {
				key += ":" + hash
			}
			return ReplayFingerprint{Key: key, Resource: proof.Path}
		}
	}
	return ReplayFingerprintForCall(name, normalizedArgs)
}

func IsReadOnlyExploration(name string) bool {
	switch OperationClassForName(name) {
	case OperationInspection,
		OperationRuntimeContextRead,
		OperationArtifactRead,
		OperationWorkspaceInspect,
		OperationCapabilityInventory,
		OperationTaskInspection,
		OperationMemoryRead,
		OperationDataRead,
		OperationWebRead:
		return true
	default:
		return false
	}
}

func MakesExecutionProgress(name string) bool {
	switch OperationClassForName(name) {
	case OperationArtifactWrite,
		OperationAuthorityWrite,
		OperationScheduling,
		OperationExecution,
		OperationWebActuate,
		OperationDelegation,
		OperationDataWrite,
		OperationConfigWrite:
		return true
	default:
		return false
	}
}

func replayFingerprintKeyForOperation(op OperationClass, rawArgs string, metadata json.RawMessage) (string, string) {
	switch op {
	case OperationArtifactWrite:
		if proof, ok := ParseArtifactProof(metadata); ok {
			path := strings.TrimSpace(strings.ToLower(proof.Path))
			if path != "" {
				hash := strings.TrimSpace(proof.ContentSHA256)
				if hash == "" {
					hash = artifactWriteContentHash(rawArgs)
				}
				key := string(op) + ":" + path
				if hash != "" {
					key += ":" + hash
				}
				return key, proof.Path
			}
		}
		if path := firstSemanticResource(rawArgs, pathargs.FileAliases...); path != "" {
			key := string(op) + ":" + path
			if hash := artifactWriteContentHash(rawArgs); hash != "" {
				key += ":" + hash
			}
			return key, path
		}
	case OperationAuthorityWrite:
		if resource := firstSemanticResource(rawArgs, "key", "name", "target", "target_id", "id"); resource != "" {
			return string(op) + ":" + resource, resource
		}
	}
	return "", ""
}

func firstSemanticResource(rawArgs string, keys ...string) string {
	parsed := parseJSONMap(rawArgs)
	if len(parsed) == 0 {
		return ""
	}
	for _, key := range keys {
		value, ok := parsed[key]
		if !ok {
			continue
		}
		if text := strings.TrimSpace(toStringValue(value)); text != "" {
			return strings.ToLower(text)
		}
	}
	return ""
}

func parseJSONMap(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil
	}
	return decoded
}

func toStringValue(v any) string {
	switch value := v.(type) {
	case string:
		return value
	default:
		buf, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return string(buf)
	}
}

func canonicalArgumentShape(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return strings.ToLower(raw)
	}
	buf, err := json.Marshal(decoded)
	if err != nil {
		return strings.ToLower(raw)
	}
	return strings.ToLower(string(buf))
}

// artifactWriteContentHash hashes the content payload of a file-writing tool
// call so rewriting the same path with different content produces a distinct
// replay key while repeating the exact same write stays suppressed (#253).
func artifactWriteContentHash(rawArgs string) string {
	parsed := parseJSONMap(rawArgs)
	if len(parsed) == 0 {
		return ""
	}
	for _, key := range []string{"content", "text", "body"} {
		if v, ok := parsed[key]; ok {
			return sha256Hex(toStringValue(v))
		}
	}
	if oldStr, ok := parsed["old_string"]; ok {
		return sha256Hex(toStringValue(oldStr) + "\x00" + toStringValue(parsed["new_string"]))
	}
	if oldText, ok := parsed["old_text"]; ok {
		return sha256Hex(toStringValue(oldText) + "\x00" + toStringValue(parsed["new_text"]))
	}
	return ""
}
