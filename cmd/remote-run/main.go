// Fixed SSH entrypoint. The runner owns its inventory and connection settings.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kiki-ops/internal/dispatch"
	"kiki-ops/internal/vault"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func run(input io.Reader) error {
	var req dispatch.Request
	data, err := io.ReadAll(io.LimitReader(input, 32<<20+1))
	if err != nil || len(data) > 32<<20 || json.Unmarshal(data, &req) != nil || len(req.Files) < 1 || len(req.Files) > 2048 || req.Timeout < 1 || req.Timeout > 86400 {
		return errors.New("invalid job envelope")
	}
	if !identifier.MatchString(req.Inventory) || !identifier.MatchString(req.Group) || req.Group == "all" || req.Inventory != os.Getenv("KIKI_REMOTE_INVENTORY") || req.Group != os.Getenv("KIKI_REMOTE_GROUP") {
		return errors.New("runner target mismatch")
	}
	inventory := os.Getenv("KIKI_REMOTE_HOSTS")
	if !filepath.IsAbs(inventory) {
		return errors.New("absolute inventory file required")
	}
	if info, err := os.Stat(inventory); err != nil || !info.Mode().IsRegular() {
		return errors.New("runner inventory unavailable")
	}
	root, err := os.MkdirTemp("", "kiki-job-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	entry := req.Files[0].Path
	if entry != "site.yml" && entry != "playbook.yml" {
		return errors.New("invalid entry")
	}
	for i, file := range req.Files {
		if !filepath.IsLocal(file.Path) || filepath.Clean(file.Path) != file.Path || (i > 0 && (!strings.HasPrefix(file.Path, "roles/") || entry != "site.yml")) {
			return errors.New("invalid artifact path")
		}
		dest := filepath.Join(root, file.Path)
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(file.Content)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return errors.New("cannot stage playbook")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.Timeout)*time.Second)
	defer cancel()
	args := []string{"-i", inventory, entry, "--limit", req.Group}
	file, err := vault.Resolve(req.Inventory)
	if err != nil || req.Vault != (file != "") {
		return vault.Invalid
	}
	if req.Check {
		args = append(args, "--check")
		if file == "" {
			args = append(args, "--diff")
		}
	}
	cmd := exec.CommandContext(ctx, "ansible-playbook", args...)
	cmd.Dir = root
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	for _, key := range []string{"PATH", "HOME", "LANG", "SSH_AUTH_SOCK", "ANSIBLE_CONFIG", "ANSIBLE_COLLECTIONS_PATH"} {
		if val, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+val)
		}
	}
	cmd.Env = append(cmd.Env, "ANSIBLE_FORCE_COLOR=0", "PYTHONUNBUFFERED=1")
	vault.Protect(cmd, file)
	return cmd.Run()
}
func main() {
	if err := entry(); err != nil {
		var status *exec.ExitError
		if errors.As(err, &status) && status.ExitCode() > 0 {
			os.Exit(status.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
