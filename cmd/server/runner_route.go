package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kiki-ops/internal/dispatch"
	"kiki-ops/internal/vault"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type runnerRoute struct {
	actor     string
	Recover   bool              `json:"recover,omitempty"`
	MinMemory int64             `json:"min_available_mb,omitempty"`
	MinDisk   int64             `json:"min_disk_mb,omitempty"`
	Pool      string            `json:"pool"`
	Peers     map[string]string `json:"peers"`
}

func routeFor(j jobRecord) (runnerRoute, error) {
	var routes map[string]runnerRoute
	invalid := errors.New("invalid remote runner configuration")
	if json.Unmarshal([]byte(setting("KIKI_RUNNER_ROUTES", "{}")), &routes) != nil || routes == nil {
		return runnerRoute{}, invalid
	}
	route, ok := routes[j.Inventory+"/"+j.Group]
	if !ok {
		return runnerRoute{}, nil
	}
	if !peerName.MatchString(route.Pool) || len(route.Peers) == 0 || route.MinMemory < 0 || route.MinDisk < 0 {
		return runnerRoute{}, invalid
	}
	for name, alias := range route.Peers {
		if !peerName.MatchString(name) || name != strings.ToUpper(name) || !inventoryName.MatchString(alias) || strings.HasPrefix(alias, "-") || strings.HasPrefix(alias, ".") {
			return runnerRoute{}, invalid
		}
	}
	return route, nil
}

func remoteJobCommand(ctx context.Context, alias string, j jobRecord, operation string, timeout int) (*exec.Cmd, error) {
	return sessionCommand(ctx, alias, j, operation, timeout, &dispatch.Session{})
}
func sessionCommand(ctx context.Context, alias string, j jobRecord, operation string, timeout int, s *dispatch.Session) (*exec.Cmd, error) {
	if timeout == 0 && s.ID != "" {
		s.FenceUnaccepted = true
		return sshCommand(ctx, alias, s)
	}
	files, err := templateFiles(j)
	if err != nil {
		return nil, err
	}
	envelope := dispatch.Request{Inventory: j.Inventory, Group: j.Group, Timeout: timeout, Check: operation == "dryrun"}
	file, err := vault.Resolve(j.Inventory)
	if err != nil {
		return nil, err
	}
	envelope.Vault = file != ""
	for _, file := range files {
		envelope.Files = append(envelope.Files, dispatch.File{Path: file.Path, Content: file.Content})
	}
	if s.ID != "" {
		s.Start = &envelope
		return sshCommand(ctx, alias, s)
	}
	return sshCommand(ctx, alias, envelope)
}
func sshCommand(ctx context.Context, alias string, body any) (*exec.Cmd, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	entry := setting("KIKI_RUNNER_ENTRYPOINT", "kiki-remote-run")
	if entry != "kiki-remote-run" && (!regexp.MustCompile(`^/[A-Za-z0-9_./-]+/kiki-remote-run$`).MatchString(entry) || filepath.Clean(entry) != entry) {
		return nil, errors.New("invalid SSH runner entrypoint")
	}
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no"}
	if config := setting("KIKI_RUNNER_SSH_CONFIG", ""); config != "" {
		if !filepath.IsAbs(config) {
			return nil, errors.New("absolute SSH config required")
		}
		args = append(args, "-F", config)
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, alias, entry)...)
	cmd.Env = dispatch.ToolEnv()
	cmd.Stdin = bytes.NewReader(data)
	return cmd, nil
}
