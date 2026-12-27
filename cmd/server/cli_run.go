package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var cliInventoryHost = regexp.MustCompile(`^[A-Za-z0-9_.:\[\]-]+$`)

func cliRunFile(dir, pattern, content string) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := file.Name()
	_, err = file.WriteString(content)
	closeErr := file.Close()
	if err != nil {
		return "", err
	}
	return name, closeErr
}

func cliRunInventory(dir, work, inventory string) (string, error) {
	inventory = strings.TrimSpace(inventory)
	if inventory == "" {
		return "", nil
	}
	for _, name := range inventoryNames() {
		if inventory == name {
			return inventoryPath(name)
		}
	}
	if _, err := os.Stat(inventory); err == nil {
		resolved, err := filepath.EvalSymlinks(inventory)
		if err != nil {
			return "", err
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return "", err
		}
		for _, root := range []string{work, "/app", "inventories"} {
			root, err = filepath.Abs(root)
			if err != nil {
				continue
			}
			if rel, e := filepath.Rel(root, resolved); e == nil && filepath.IsLocal(rel) {
				return resolved, nil
			}
		}
		return "", errors.New("inventory file must be under the configured work or inventory directory")
	}
	hosts := []string{}
	for _, host := range strings.Split(inventory, ",") {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if !cliInventoryHost.MatchString(host) || strings.HasPrefix(host, "-") {
			return "", errors.New("invalid inventory host")
		}
		hosts = append(hosts, host)
	}
	if len(hosts) == 0 {
		return "", nil
	}
	return cliRunFile(dir, "inventory-*.ini", "[all]\n"+strings.Join(hosts, "\n")+"\n")
}

func validateCLIYAML(source string) error {
	if strings.TrimSpace(source) == "" {
		return errors.New("YAML content is empty")
	}
	decoder := yaml.NewDecoder(strings.NewReader(source))
	for {
		var doc any
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("YAML parse failed")
		}
	}
	return nil
}

func runCLIAnsible(ctx context.Context, source, inventory, mode string) (map[string]any, error) {
	work, err := filepath.Abs(setting("WORK_DIR", setting("DATA_DIR", "data")))
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(work, "runs")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	playbook, err := cliRunFile(dir, "playbook-*.yml", source)
	if err != nil {
		return nil, err
	}
	path, err := ansiblePath(ctx, playbook)
	if err != nil {
		return nil, err
	}
	args := []string{}
	switch mode {
	case "syntax":
		args = append(args, "--syntax-check")
	case "check":
		args = append(args, "--check")
	case "apply":
	default:
		return nil, errors.New("unsupported mode")
	}
	args = append(args, path)
	inv, err := cliRunInventory(dir, work, inventory)
	if err != nil {
		return nil, err
	}
	if inv != "" {
		inv, err = ansiblePath(ctx, inv)
		if err != nil {
			return nil, err
		}
		args = append(args, "-i", inv)
	}
	cmd := ansibleCommand(ctx, setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"), args...)
	cmd.Dir = work
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, errors.New("Ansible execution timed out or canceled")
	}
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, errors.New("ansible-playbook is unavailable")
		}
		code = exitErr.ExitCode()
	}
	return map[string]any{"ok": code == 0, "mode": mode, "returncode": code, "command": cmd.Args, "playbook_path": playbook, "stdout": stdout.String(), "stderr": stderr.String()}, nil
}

func (a *accounts) serveCLIRun(w http.ResponseWriter, r *http.Request) bool {
	browser := r.URL.Path == "/console/api/run-ansible"
	if r.Method != "POST" || (!browser && r.URL.Path != "/api/v1/run/ansible") {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	fail := func(status int, message string) {
		if browser {
			writeJSON(w, status, map[string]any{"ok": false, "error": message})
		} else {
			authError(w, status, message)
		}
	}
	input := struct {
		YAML      string `json:"yaml"`
		Inventory string `json:"inventory"`
		Mode      string `json:"mode"`
		Confirm   bool   `json:"confirm"`
	}{Mode: "syntax"}
	if browser {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			fail(400, "Invalid form")
			return true
		}
		input.YAML = r.FormValue("yaml_text")
		input.Inventory = r.FormValue("inventory")
		if mode := r.FormValue("mode"); mode != "" {
			input.Mode = mode
		}
		switch strings.ToLower(r.FormValue("confirm")) {
		case "1", "true", "yes", "on":
			input.Confirm = true
		}
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		fail(422, "Invalid Ansible request")
		return true
	}
	switch input.Mode {
	case "syntax", "check", "apply":
	default:
		fail(400, "mode must be one of: syntax, check, apply")
		return true
	}
	if input.Mode == "apply" {
		token := r.Header.Get("X-KIKI-USER-TOKEN")
		if token == "" {
			token = cookieValue(r, "kiki_user_token")
		}
		if token == "" || a.db == nil {
			fail(401, "apply requires a logged-in user token")
			return true
		}
		if _, err := a.identity(r.Context(), token); err != nil {
			fail(401, "apply requires a logged-in user token")
			return true
		}
		if !input.Confirm {
			fail(400, "apply requires confirm=true")
			return true
		}
	}
	if err := validateCLIYAML(input.YAML); err != nil {
		fail(400, err.Error())
		return true
	}
	policy, policyErr := a.teamPolicy(r)
	if policyErr != nil {
		fail(503, "팀 권한 저장소를 확인하세요.")
		return true
	}
	if policy != "" || strings.TrimSpace(setting("KIKI_DUAL_APPROVAL_INVENTORIES", "")) != "" {
		fail(403, "인벤토리 권한 또는 이중 승인 정책이 활성화되어 있습니다. 작업 API로 검증·승인 후 실행하세요.")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	result, err := runCLIAnsible(ctx, input.YAML, input.Inventory, input.Mode)
	if err != nil {
		fail(400, err.Error())
		return true
	}
	a.logCLI(ctx, user, "run-ansible", input.Mode+": "+result["playbook_path"].(string), "ansible")
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, "result": result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}
