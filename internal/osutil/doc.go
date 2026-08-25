// Package osutil is the home for operating-system differences.
//
// WHEN TO LOOK HERE: any time correct behavior depends on which OS the binary is running on —
// path spellings, file identity, platform capability checks — the question belongs to this
// package, not to the caller that happens to hit it. A caller that answers an OS question itself
// answers it alone, and the next caller with the same question answers it differently; that is
// how one Windows 8.3 short-name bug shipped fixed in one package and latent in five others.
//
// What does NOT belong here: behavior owned by a domain package whose very subject is
// OS-mediated. Process groups, job objects and liveness belong to internal/proc; signals and
// instance locks to internal/daemon; in-place binary replacement to cmd/updatecmd. Those are
// domain seams with platform implementations behind them. osutil is for the concerns that have
// no domain: questions any package could need answered.
//
// The stdlib covers less of this than it appears to. os.SameFile answers identity only when
// both operands can be stat'ed at the same moment, which recorded-then-compared paths never
// are. filepath.EvalSymlinks follows symlinks but does not expand Windows 8.3 short names and
// knows nothing about macOS /var -> /private/var. What remains after those two is what this
// package implements.
package osutil
