package main

import (
	"strings"
	"testing"
)

func TestJobLogRedactedBeforeStorage(t *testing.T) {
	var storage, stream strings.Builder
	writer := jobLogWriter{file: &storage, emit: func(_ string, m map[string]any) { stream.WriteString(m["line"].(string)) }}
	for _, chunk := range []string{"ok\n{\"access_to", "ken\":\"sensitive data\"}\n-----BEGIN PRIVATE KEY-----\n", "keyMaterial\n-----END PRIVATE KEY-----\npassword=private"} {
		if _, err := writer.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.flush(); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{stream.String(), storage.String()} {
		if !strings.Contains(text, "ok") || strings.Contains(text, "sensitive") || strings.Contains(text, "keyMaterial") || strings.Contains(text, "private") {
			t.Fatal("redaction failed")
		}
	}
}
