// Package vault resolves operator-managed Ansible password files on each runner.
package vault

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const Key = "KIKI_VAULT_FILES"

var Invalid = errors.New("invalid inventory Vault configuration")

func Resolve(inventory string) (string, error) {
	raw := os.Getenv(Key)
	if raw == "" {
		return "", nil
	}
	var files map[string]string
	if json.Unmarshal([]byte(raw), &files) != nil || files == nil {
		return "", Invalid
	}
	path, found := files[inventory]
	if !found {
		return "", nil
	}
	if runtime.GOOS == "windows" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", Invalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0177 != 0 || info.Size() == 0 || info.Size() > 4096 {
		return "", Invalid
	}
	return path, nil
}

// Never persist or stream arbitrary callback output from a Vault-enabled job.
func Protect(cmd *exec.Cmd, path string) {
	if path == "" {
		return
	}
	cmd.Env = append(cmd.Env, "ANSIBLE_VAULT_PASSWORD_FILE="+path, "ANSIBLE_NO_LOG=true", "ANSIBLE_DIFF_ALWAYS=false")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
}

func Check(cmd *exec.Cmd, path string) ([]byte, error) {
	if path == "" {
		return cmd.CombinedOutput()
	}
	Protect(cmd, path)
	return []byte("Vault: diagnostic output withheld\n"), cmd.Run()
}
