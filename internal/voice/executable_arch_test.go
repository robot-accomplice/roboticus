package voice

import (
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeMachO writes the smallest Mach-O file debug/macho parses: a 64-bit header, no load commands.
func writeMachO(t *testing.T, cpu macho.Cpu) string {
	t.Helper()
	hdr := make([]byte, 32)
	binary.LittleEndian.PutUint32(hdr[0:], macho.Magic64)
	binary.LittleEndian.PutUint32(hdr[4:], uint32(cpu))
	binary.LittleEndian.PutUint32(hdr[12:], uint32(macho.TypeExec))
	return writeExe(t, hdr)
}

// writeELF writes the smallest ELF file debug/elf parses: a 64-bit header, no sections.
func writeELF(t *testing.T, machine elf.Machine) string {
	t.Helper()
	hdr := make([]byte, 64)
	copy(hdr, elf.ELFMAG)
	hdr[elf.EI_CLASS], hdr[elf.EI_DATA], hdr[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(hdr[16:], uint16(elf.ET_EXEC))
	binary.LittleEndian.PutUint16(hdr[18:], uint16(machine))
	binary.LittleEndian.PutUint32(hdr[20:], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint16(hdr[52:], 64) // e_ehsize
	return writeExe(t, hdr)
}

func writeExe(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "piper")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// The live instance's Piper was an x86_64 binary on an arm64 Mac with no Rosetta. Every speech
// request failed at exec with "bad CPU type in executable", and the readiness check, which only
// asked whether the file existed, reported nothing. The check must refuse that binary and name why.
func TestExecutableArchProblem_RefusesABinaryForAnotherCPU(t *testing.T) {
	x86 := writeMachO(t, macho.CpuAmd64)
	err := executableArchProblem(x86, hostCPU{goos: "darwin", goarch: "arm64", rosetta: false})
	if err == nil {
		t.Fatal("an x86_64 binary on arm64 without Rosetta was accepted; it cannot start")
	}
	for _, want := range []string{"amd64", "arm64", "Rosetta"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}

	arm := writeELF(t, elf.EM_AARCH64)
	if err := executableArchProblem(arm, hostCPU{goos: "linux", goarch: "amd64"}); err == nil {
		t.Error("an arm64 ELF binary on an amd64 Linux host was accepted")
	}
}

// Rosetta runs x86_64 binaries on an arm64 Mac, so a box that has it must not be reported broken.
// Refusing it would be the same lie in the other direction.
func TestExecutableArchProblem_AcceptsWhatTheHostCanRun(t *testing.T) {
	cases := []struct {
		name string
		path string
		host hostCPU
	}{
		{"native arm64 Mach-O", writeMachO(t, macho.CpuArm64), hostCPU{goos: "darwin", goarch: "arm64"}},
		{"x86_64 Mach-O under Rosetta", writeMachO(t, macho.CpuAmd64), hostCPU{goos: "darwin", goarch: "arm64", rosetta: true}},
		{"native amd64 ELF", writeELF(t, elf.EM_X86_64), hostCPU{goos: "linux", goarch: "amd64"}},
		// Not a binary we can read (a wrapper script): the check skips rather than guesses.
		{"shell script", writeExe(t, []byte("#!/bin/sh\nexec piper \"$@\"\n")), hostCPU{goos: "darwin", goarch: "arm64"}},
	}
	for _, tc := range cases {
		if err := executableArchProblem(tc.path, tc.host); err != nil {
			t.Errorf("%s: refused a binary the host can run: %v", tc.name, err)
		}
	}
}
