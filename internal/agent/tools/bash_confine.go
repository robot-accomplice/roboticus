package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/security"
)

// bashTmpDirName is the private TMPDIR inside the workspace. A confined command cannot write the
// shared /tmp, so without this every mktemp would fail.
const bashTmpDirName = ".tmp"

// confineCommand is the platform confiner. It is a variable only so tests can observe the roots
// it is given and force a failure; production never reassigns it.
var confineCommand = security.ConfineCommand

// confineBash rewrites a bash invocation so that it can write only beneath the workspace, the
// file-tool allowed paths and sandbox.allowed_paths, with TMPDIR and toolchain cache directories
// inside the workspace, the protected paths unreadable and the scrubbed child env (KOP-313).
// Its error means the command must not run.
func confineBash(tctx *Context, name string, args []string) (string, []string, []string, error) {
	tmp := filepath.Join(tctx.Workspace, bashTmpDirName)
	cacheRoot := filepath.Join(tmp, "cache")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		return "", nil, nil, fmt.Errorf("create private TMPDIR %s: %w", tmp, err)
	}
	roots := append([]string{tctx.Workspace}, tctx.AllowedPaths...)
	roots = append(roots, tctx.BashExtraWritableRoots...)
	// ChildEnv keeps the last value of a name, so this TMPDIR replaces the daemon one.
	env := security.ChildEnv(append(os.Environ(), "TMPDIR="+tmp), tctx.BashEnvPassthrough)
	// Toolchain caches default to $HOME/Library/Caches (macOS) or $HOME/.cache (Linux),
	// which the sandbox blocks. Point them inside the workspace's private .tmp/cache so
	// `go test`, `pip`, `uv`, and `npm` work without widening writable roots.
	env = appendDefaultEnv(env,
		"GOCACHE", filepath.Join(cacheRoot, "go-build"),
		"XDG_CACHE_HOME", cacheRoot,
		"PIP_CACHE_DIR", filepath.Join(cacheRoot, "pip"),
		"UV_CACHE_DIR", filepath.Join(cacheRoot, "uv"),
		"npm_config_cache", filepath.Join(cacheRoot, "npm"),
	)

	cName, cArgs, cEnv, err := confineCommand(name, args, env, roots, tctx.ProtectedPaths)
	if err != nil {
		log.Warn().Err(err).Str("session", tctx.SessionID).Strs("roots", roots).
			Msg("bash: refused, command could not be confined")
		return "", nil, nil, err
	}
	log.Debug().Str("session", tctx.SessionID).Strs("roots", roots).Msg("bash: command confined")
	return cName, cArgs, cEnv, nil
}

// appendDefaultEnv appends key=value pairs only for keys not already present in env
// (so an operator's explicit BashEnvPassthrough entry wins).
func appendDefaultEnv(env []string, kvPairs ...string) []string {
	existing := make(map[string]struct{}, len(env))
	for _, entry := range env {
		if k, _, ok := strings.Cut(entry, "="); ok {
			existing[k] = struct{}{}
		}
	}
	for i := 0; i+1 < len(kvPairs); i += 2 {
		k, v := kvPairs[i], kvPairs[i+1]
		if _, ok := existing[k]; !ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}
