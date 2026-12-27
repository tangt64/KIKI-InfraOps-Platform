package main

import (
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed lookup_trace.py
var lookupTraceSource []byte

func prepareLookupTrace() (string, func(), error) {
	dir, err := os.MkdirTemp("", "kiki-lookup-trace-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err = os.WriteFile(filepath.Join(dir, "sitecustomize.py"), lookupTraceSource, 0600); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return dir, cleanup, nil
}
