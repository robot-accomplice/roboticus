package llm

import (
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rs/zerolog/log"
)

// EnsureRuntimeBinariesSigned ad-hoc code-signs every Mach-O binary and dylib under
// binDir on macOS. Runtime archives (the embedder llama.cpp build, the voice piper
// build) can carry a code signature that macOS AMFI/taskgated REJECTS once the files
// are extracted to the instance runtime dir: the kernel SIGKILLs the process at exec
// ("Code Signature Invalid" / "Taskgated Invalid Signature") before it runs an
// instruction, silently bricking the bundled sidecars (embedder falls to the n-gram
// floor, the chat host is connection-refused). A `codesign --verify` PASSES on disk
// in this state, so the only reliable repair is to re-sign ad-hoc.
//
// It is called both at install time (so a fresh runtime is runnable) and as a
// daemon-start self-heal (so a runtime already in the invalid state is repaired
// before the sidecar is spawned, instead of a tight kill/retry loop). No-op off
// darwin; a missing codesign warns and returns nil rather than blocking startup. A
// real sign failure is returned so callers can surface it.
func EnsureRuntimeBinariesSigned(binDir string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	codesignPath, err := exec.LookPath("codesign")
	if err != nil {
		log.Warn().Str("dir", binDir).Msg("codesign not found; cannot ensure runtime binaries are runnable (bundled sidecars may fail to start)")
		return nil
	}
	return filepath.WalkDir(binDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		// Sign real files only: symlinks resolve to a target signed on its own pass.
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		machO, err := isMachOFile(path)
		if err != nil {
			return err
		}
		if !machO {
			return nil // LICENSE, model GGUFs, configs, etc. are not signable
		}
		if out, err := exec.Command(codesignPath, "--force", "--sign", "-", path).CombinedOutput(); err != nil {
			return &runtimeSignError{path: path, out: strings.TrimSpace(string(out)), err: err}
		}
		return nil
	})
}

type runtimeSignError struct {
	path string
	out  string
	err  error
}

func (e *runtimeSignError) Error() string {
	return "codesign " + filepath.Base(e.path) + ": " + e.err.Error() + ": " + e.out
}

func (e *runtimeSignError) Unwrap() error { return e.err }

// isMachOFile reports whether path begins with a Mach-O (thin or universal/fat)
// magic number, so EnsureRuntimeBinariesSigned skips co-located non-executables
// (LICENSE, model GGUFs, JSON). The four raw bytes are compared in both byte orders
// because a thin arm64/x86-64 image is little-endian on disk while a fat header is
// big-endian.
func isMachOFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, nil // shorter than 4 bytes: not Mach-O
	}
	switch binary.BigEndian.Uint32(magic[:]) {
	case 0xFEEDFACE, 0xFEEDFACF, // MH_MAGIC / MH_MAGIC_64 (big-endian on disk)
		0xCEFAEDFE, 0xCFFAEDFE, // MH_CIGAM / MH_CIGAM_64 (little-endian thin image on disk)
		0xCAFEBABE, 0xBEBAFECA: // FAT_MAGIC / FAT_CIGAM (universal binary)
		return true, nil
	}
	return false, nil
}
