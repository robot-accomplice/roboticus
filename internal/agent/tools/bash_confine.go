package tools

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/rs/zerolog/log"

	"kopos/internal/security"
)

// bashTmpDirName is the private TMPDIR inside the workspace. A confined command cannot write the
// shared /tmp, so without this every mktemp would fail.
const bashTmpDirName = ".tmp"

// confineCommand is the platform confiner. It is a variable only so tests can observe the roots
// it is given and force a failure; production never reassigns it.
var confineCommand = security.ConfineCommand

// confineBash rewrites a bash invocation so that it can write only beneath the workspace, the
// file-tool allowed paths and sandbox.allowed_paths, with TMPDIR inside the workspace, the
// protected paths unreadable and the scrubbed child env (KOP-313). Its error means the command
// must not run.
func confineBash(tctx *Context, name string, args []string) (string, []string, []string, error) {
	tmp := filepath.Join(tctx.Workspace, bashTmpDirName)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", nil, nil, fmt.Errorf("create private TMPDIR %s: %w", tmp, err)
	}
	roots := append([]string{tctx.Workspace}, tctx.AllowedPaths...)
	roots = append(roots, tctx.BashExtraWritableRoots...)
	// ChildEnv keeps the last value of a name, so this TMPDIR replaces the daemon one.
	env := security.ChildEnv(append(os.Environ(), "TMPDIR="+tmp), tctx.BashEnvPassthrough)

	cName, cArgs, cEnv, err := confineCommand(name, args, env, roots, tctx.ProtectedPaths)
	if err != nil {
		log.Warn().Err(err).Str("session", tctx.SessionID).Strs("roots", roots).
			Msg("bash: refused, command could not be confined")
		return "", nil, nil, err
	}
	log.Debug().Str("session", tctx.SessionID).Strs("roots", roots).Msg("bash: command confined")
	return cName, cArgs, cEnv, nil
}
