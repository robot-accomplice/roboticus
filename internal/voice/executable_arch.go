package voice

import (
	"debug/elf"
	"debug/macho"
	"fmt"
	"os"
	"runtime"
)

// rosettaRuntimePath exists when Rosetta 2 is installed on an Apple Silicon Mac.
const rosettaRuntimePath = "/Library/Apple/usr/libexec/oah/libRosettaRuntime"

// hostCPU is what decides whether a binary can start here.
type hostCPU struct {
	goos, goarch string
	rosetta      bool
}

func currentHostCPU() hostCPU {
	h := hostCPU{goos: runtime.GOOS, goarch: runtime.GOARCH}
	if h.goos == "darwin" && h.goarch == "arm64" {
		_, err := os.Stat(rosettaRuntimePath)
		h.rosetta = err == nil
	}
	return h
}

// runnableHere returns path unchanged when this host can execute it, and an unavailable error
// that names both CPUs when it cannot. A resolver that only checks that a file exists hands the
// runtime a binary that fails at exec with "bad CPU type in executable", and its readiness check
// reports the box healthy.
func runnableHere(path, what string) (string, error) {
	if err := executableArchProblem(path, currentHostCPU()); err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("%s %q cannot start: %w", what, path, err))
	}
	return path, nil
}

// executableArchProblem reports a Mach-O or ELF binary built only for CPUs the host cannot run. A
// file it cannot read as either (a script, another format) is not judged: skip, do not guess.
func executableArchProblem(path string, host hostCPU) error {
	archs, ok := binaryArchs(path)
	if !ok {
		return nil
	}
	for _, a := range archs {
		if a == host.goarch || (a == "amd64" && host.goos == "darwin" && host.goarch == "arm64" && host.rosetta) {
			return nil
		}
	}
	if host.goos == "darwin" && host.goarch == "arm64" {
		return fmt.Errorf("it is built for %v and this host is arm64 with no Rosetta", archs)
	}
	return fmt.Errorf("it is built for %v and this host is %s", archs, host.goarch)
}

// binaryArchs lists the CPU architectures a binary holds, in GOARCH names.
func binaryArchs(path string) ([]string, bool) {
	if fat, err := macho.OpenFat(path); err == nil {
		defer func() { _ = fat.Close() }()
		var out []string
		for _, a := range fat.Arches {
			out = append(out, machoArch(a.Cpu))
		}
		return out, true
	}
	if f, err := macho.Open(path); err == nil {
		defer func() { _ = f.Close() }()
		return []string{machoArch(f.Cpu)}, true
	}
	if f, err := elf.Open(path); err == nil {
		defer func() { _ = f.Close() }()
		return []string{elfArch(f.Machine)}, true
	}
	return nil, false
}

func machoArch(c macho.Cpu) string {
	switch c {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "amd64"
	}
	return c.String()
}

func elfArch(m elf.Machine) string {
	switch m {
	case elf.EM_AARCH64:
		return "arm64"
	case elf.EM_X86_64:
		return "amd64"
	}
	return m.String()
}
