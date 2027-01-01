package main

import (
	"strings"
	"testing"
)

func TestProductionRoleDefaults(t *testing.T) {
	t.Setenv("PLATFORM_ADMIN_USERS", "")
	t.Setenv("PLATFORM_OPERATOR_USERS", "")
	t.Setenv("APP_ENV", "production")
	if effectivePlatformRole("new", "") != "viewer" {
		t.Fatal("default role")
	}
	t.Setenv("PLATFORM_ADMIN_USERS", "opsadmin")
	if effectivePlatformRole("opsadmin", "invalid") != "viewer" || effectivePlatformRole("opsadmin", "") != "admin" || effectivePlatformRole("new", "operator") != "operator" {
		t.Fatal("role precedence")
	}
}

func TestLogCredentialFormats(t *testing.T) {
	for _, s := range []string{"Authorization: Basic hiddenValue", "Cookie: id=a; session=hiddenValue", "postgresql://app:hiddenValue@localhost/db", "redis://app:hiddenValue@local"} {
		if strings.Contains(redactText(s), "hiddenValue") {
			t.Fatal("credential retained")
		}
	}
}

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
