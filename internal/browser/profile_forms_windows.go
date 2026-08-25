//go:build windows

package browser

import "golang.org/x/sys/windows"

// dosPathForms returns the 8.3-short-name and long-path spellings of p, skipping p itself and any
// form the API cannot produce (GetShortPathName requires the path to exist). Windows reaches temp
// and per-user directories through 8.3 short names (RUNNER~1) as readily as through their long
// spellings, and EvalSymlinks does not close that equivalence class: a browser launched with one
// spelling asked about via the other would read as a stranger, and in the reclaim path a stranger
// is a deleted profile.
func dosPathForms(p string) []string {
	var forms []string
	seen := map[string]bool{p: true}
	for _, call := range []func(*uint16, *uint16, uint32) (uint32, error){
		windows.GetShortPathName,
		windows.GetLongPathName,
	} {
		if s, ok := expandPath(p, call); ok && !seen[s] {
			seen[s] = true
			forms = append(forms, s)
		}
	}
	return forms
}

// expandPath runs one of the Get*PathName conversions: the first call sizes the buffer, the
// second fills it.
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
