//go:build windows

package osutil

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// longPathForm expands any 8.3 short-name components in p to their long spellings. It is the
// half of canonicalization EvalSymlinks does not do on Windows.
func longPathForm(p string) (string, bool) {
	return expandPath(p, windows.GetLongPathName)
}

// dosPathForms returns the spellings of p that name the same directory but that EvalSymlinks
// does not produce. Windows reaches temp and per-user directories through 8.3 short names
// (RUNNER~1) as readily as through their long spellings, and the two MIX freely: a %TEMP% value
// is stored shortened while everything a program creates below it keeps its long name, so a
// command line routinely reads C:\Users\RUNNER~1\AppData\...\LongName. No single whole-path
// conversion covers that, so every ancestor prefix is expanded both ways and rejoined with the
// remainder as spelled.
func dosPathForms(p string) []string {
	seen := map[string]bool{p: true}
	var forms []string
	add := func(s string, ok bool) {
		if !ok || seen[s] {
			return
		}
		seen[s] = true
		forms = append(forms, s)
	}
	add(expandPath(p, windows.GetShortPathName))
	add(expandPath(p, windows.GetLongPathName))
	// Every ancestor prefix in turn, with the remainder kept as spelled. The volume root is never
	// a prefix worth converting, and a conversion that changes nothing dedups to p itself.
	volMin := len(filepath.VolumeName(p)) + 1
	for i, r := range p {
		if i < volMin || (r != '\\' && r != '/') {
			continue
		}
		prefix, rest := p[:i], p[i:]
		if short, ok := expandPath(prefix, windows.GetShortPathName); ok {
			add(short+rest, true)
		}
		if long, ok := expandPath(prefix, windows.GetLongPathName); ok {
			add(long+rest, true)
		}
	}
	return forms
}

// expandPath runs one of the Get*PathName conversions: the first call sizes the buffer, the
// second fills it. The conversions fail for paths that do not exist, and a failed conversion is
// simply not a candidate.
func expandPath(p string, call func(*uint16, *uint16, uint32) (uint32, error)) (string, bool) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	n, err := call(p16, nil, 0)
	if n == 0 {
		return "", false
	}
	buf := make([]uint16, n)
	n, err = call(p16, &buf[0], n)
	if err != nil || n == 0 || int(n) > len(buf) {
		return "", false
	}
	return windows.UTF16ToString(buf[:n]), true
}
