// Code organization: part of package pipeline, split from artifact_expectations.go (~500-line cap).
package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func CompareArtifactConformance(expected []ExpectedArtifactSpec, proofs []agenttools.ArtifactProof) ArtifactConformance {
	conformance := ArtifactConformance{
		Expected: append([]ExpectedArtifactSpec(nil), expected...),
	}
	if len(expected) == 0 {
		return conformance
	}

	matchedProofs := make(map[int]struct{}, len(proofs))

	for _, spec := range expected {
		proof, proofIndex, ok := artifactProofForSpec(spec, proofs)
		if !ok {
			conformance.Missing = append(conformance.Missing, spec)
			continue
		}
		matchedProofs[proofIndex] = struct{}{}
		if !proof.ExactContentIncluded {
			conformance.Mismatched = append(conformance.Mismatched, ArtifactContentMismatch{
				Path:     spec.Path,
				Expected: spec.ExactContent,
				Actual:   proof.ContentPreview,
				Reason:   "exact_content_unavailable",
			})
			continue
		}
		if normalizeArtifactContent(proof.Content) != normalizeArtifactContent(spec.ExactContent) {
			conformance.Mismatched = append(conformance.Mismatched, ArtifactContentMismatch{
				Path:     spec.Path,
				Expected: spec.ExactContent,
				Actual:   proof.Content,
				Reason:   "content_mismatch",
			})
			continue
		}
		conformance.MatchedPath = append(conformance.MatchedPath, spec.Path)
	}

	expectedSet := make(map[string]struct{}, len(expected))
	expectedBaseSet := make(map[string]struct{}, len(expected))
	for _, spec := range expected {
		recordArtifactSupport(spec.Path, expectedSet, expectedBaseSet)
	}
	for i, proof := range proofs {
		key := normalizeArtifactPath(proof.Path)
		if _, ok := matchedProofs[i]; ok {
			continue
		}
		base := artifactBaseName(key)
		if _, ok := expectedSet[key]; ok {
			continue
		}
		if base != "" && !requiresAbsoluteArtifactMatch(expected) {
			if _, ok := expectedBaseSet[base]; ok {
				continue
			}
		}
		conformance.Unexpected = append(conformance.Unexpected, proof.Path)
	}

	return conformance
}

func artifactProofForSpec(spec ExpectedArtifactSpec, proofs []agenttools.ArtifactProof) (agenttools.ArtifactProof, int, bool) {
	if isRootedArtifactPath(spec.Path) {
		expected := normalizeArtifactPathForExactMatch(spec.Path)
		for i, proof := range proofs {
			for _, candidate := range []string{proof.ResolvedPath, proof.Path} {
				candidate = strings.TrimSpace(candidate)
				if candidate == "" || !isRootedArtifactPath(candidate) {
					continue
				}
				if strings.EqualFold(normalizeArtifactPathForExactMatch(candidate), expected) {
					return proof, i, true
				}
			}
		}
		return agenttools.ArtifactProof{}, -1, false
	}
	key := normalizeArtifactPath(spec.Path)
	for i, proof := range proofs {
		if normalizeArtifactPath(proof.Path) == key {
			return proof, i, true
		}
	}
	return agenttools.ArtifactProof{}, -1, false
}

func requiresAbsoluteArtifactMatch(expected []ExpectedArtifactSpec) bool {
	for _, spec := range expected {
		if isRootedArtifactPath(spec.Path) {
			return true
		}
	}
	return false
}

func CompareArtifactClaims(content string, expected []ExpectedArtifactSpec, sourceInputs []string, proofs []agenttools.ArtifactProof, inspection []agenttools.InspectionProof, prompt string) ArtifactClaimConformance {
	conformance := ArtifactClaimConformance{}
	if shouldSkipArtifactClaimChecks(expected, proofs, inspection, prompt) {
		return conformance
	}
	claims := extractClaimedArtifactPaths(content)
	conformance.Claimed = append([]string(nil), claims...)
	if len(claims) == 0 {
		return conformance
	}

	supported := make(map[string]struct{}, len(expected)+len(proofs))
	supportedBase := make(map[string]struct{}, len(expected)+len(proofs))
	for _, spec := range expected {
		recordArtifactSupport(spec.Path, supported, supportedBase)
	}
	for _, source := range sourceInputs {
		recordArtifactSupport(source, supported, supportedBase)
	}
	for _, proof := range proofs {
		recordArtifactSupport(proof.Path, supported, supportedBase)
	}

	for _, claim := range claims {
		key := normalizeArtifactPath(claim)
		base := artifactBaseName(key)
		if _, ok := supported[key]; ok {
			continue
		}
		if base != "" {
			if _, ok := supportedBase[base]; ok {
				continue
			}
		}
		conformance.UnsupportedClaim = append(conformance.UnsupportedClaim, claim)
	}

	return conformance
}

func shouldSkipArtifactClaimChecks(expected []ExpectedArtifactSpec, proofs []agenttools.ArtifactProof, inspection []agenttools.InspectionProof, prompt string) bool {
	if len(expected) > 0 {
		return false
	}
	if len(proofs) > 0 {
		return false
	}
	if len(sourceArtifactRefPattern.FindAllStringSubmatch(prompt, -1)) > 0 {
		return false
	}
	if len(inspection) > 0 {
		return true
	}
	return true
}

func classifySourceArtifactRefs(prompt string, expected []ExpectedArtifactSpec) []string {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	expectedSet := make(map[string]struct{}, len(expected))
	expectedBaseSet := make(map[string]struct{}, len(expected))
	for _, spec := range expected {
		recordArtifactSupport(spec.Path, expectedSet, expectedBaseSet)
	}
	var refs []string
	seen := make(map[string]struct{})
	for _, match := range sourceArtifactRefPattern.FindAllStringSubmatch(prompt, -1) {
		if len(match) < 2 {
			continue
		}
		path := strings.TrimSpace(match[1])
		key := normalizeArtifactPath(path)
		if key == "" {
			continue
		}
		base := artifactBaseName(key)
		if _, ok := expectedSet[key]; ok {
			continue
		}
		if base != "" {
			if _, ok := expectedBaseSet[base]; ok {
				continue
			}
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		refs = append(refs, path)
	}
	return refs
}

func CompareSourceArtifactConformance(sourceInputs []string, reads []agenttools.ArtifactReadProof) SourceArtifactConformance {
	conformance := SourceArtifactConformance{
		ExpectedSources: append([]string(nil), sourceInputs...),
	}
	if len(sourceInputs) == 0 {
		return conformance
	}
	readSet := make(map[string]struct{}, len(reads))
	readBaseSet := make(map[string]struct{}, len(reads))
	for _, read := range reads {
		recordArtifactSupport(read.Path, readSet, readBaseSet)
	}
	for _, source := range sourceInputs {
		key := normalizeArtifactPath(source)
		base := artifactBaseName(key)
		if _, ok := readSet[key]; ok {
			conformance.ReadPaths = append(conformance.ReadPaths, source)
			continue
		}
		if base != "" {
			if _, ok := readBaseSet[base]; ok {
				conformance.ReadPaths = append(conformance.ReadPaths, source)
				continue
			}
		}
		conformance.Unread = append(conformance.Unread, source)
	}
	return conformance
}

func parseInlineExpectedArtifactSpecs(prompt, baseDir string) []ExpectedArtifactSpec {
	matches := inlineExactArtifactPattern.FindAllStringSubmatchIndex(prompt, -1)
	if len(matches) == 0 {
		return nil
	}

	var specs []ExpectedArtifactSpec
	for i, match := range matches {
		pathBaseDir := baseDir
		if len(match) >= 6 && match[4] >= 0 && match[5] >= 0 {
			pathBaseDir = artifactContextBaseDir(prompt[match[4]:match[5]], baseDir)
		}
		path := resolveExpectedArtifactPath(prompt[match[2]:match[3]], pathBaseDir)
		contentStart := match[1]
		contentEnd := len(prompt)
		if i+1 < len(matches) {
			contentEnd = matches[i+1][0]
		}
		content := trimExpectedArtifactContent(prompt[contentStart:contentEnd])
		if content == "" {
			continue
		}
		specs = append(specs, ExpectedArtifactSpec{
			ArtifactKind: classifyArtifactKind(prompt, path),
			Path:         path,
			ExactContent: content,
		})
	}
	return specs
}
