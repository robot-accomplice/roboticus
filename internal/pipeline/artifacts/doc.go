// Package artifacts holds the artifact contract of a turn: the parser that reads
// the expected artifact paths and exact contents from a prompt, the
// artifact-write predicates, and the comparison of written artifacts and claims
// against that contract. It imports turntext and agenttools only, so
// task synthesis and the turn policy can import it (KOP-441).
package artifacts
