package core

import (
	"fmt"
	"os"
	"path/filepath"
)

// safeUnmarshalConfig parses raw TOML into a Config over defaults, recovering any
// decoder panic (e.g. a table where a scalar is expected) into an error. It is the
// only safe way to turn untrusted raw config bytes into a Config: a malformed or
// type-invalid file is rejected, never crashing the process or being written blind.
func safeUnmarshalConfig(content []byte) (cfg Config, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config parse error: %v", r)
		}
	}()
	cfg = DefaultConfig()
	if e := tomlUnmarshal(content, &cfg); e != nil {
		return cfg, e
	}
	return cfg, nil
}

// ConfigFilePerm is the mode every config write uses: OWNER-ONLY.
//
// The config carries inline provider api_key values, so writing it 0o644 leaked every credential
// to any other local user on the machine — a world-readable secrets file. 0o600 costs nothing: the
// daemon and CLI run as the config's owner, which is the only party with any business reading it.
const ConfigFilePerm = 0o600

// atomicWriteFile writes content to path atomically via a sibling temp file +
// os.Rename, so a crash / disk-full / SIGKILL mid-write can never truncate the live
// config: a reader sees either the complete old file or the complete new one.
func atomicWriteFile(path string, content []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once the rename succeeds
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
