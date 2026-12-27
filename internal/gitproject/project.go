package gitproject

import (
	"bytes"
	"context"
	"errors"
	"io"
	"kiki-ops/internal/dispatch"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type File struct {
	Title  string `yaml:"title"`
	Blocks []struct {
		Module  string         `yaml:"module" json:"module"`
		Role    string         `yaml:"role" json:"role"`
		Value   string         `yaml:"value" json:"value"`
		Options map[string]any `yaml:"options" json:"options,omitempty"`
	} `yaml:"blocks"`
}

var gitRevision = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._/-]*$`)
var Commit = regexp.MustCompile(`^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$`)

func projectGit(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = []string{}
	for _, entry := range dispatch.ToolEnv() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "KIKI_OPS_TOKEN":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	return cmd
}

func Remote(ctx context.Context, repo, remote, ref, file string) (File, string, error) {
	var empty File
	if !regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`).MatchString(remote) || !gitRevision.MatchString(ref) || strings.Contains(ref, "..") {
		return empty, "", errors.New("invalid Git remote or ref")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	raw, err := projectGit(ctx, "-C", repo, "remote", "get-url", "--", remote).Output()
	if err != nil {
		return empty, "", errors.New("configured Git remote not found")
	}
	target := strings.TrimSpace(string(raw))
	if strings.Contains(target, "://") {
		u, e := url.Parse(target)
		if e != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "ssh") || u.Scheme == "https" && u.User != nil {
			return empty, "", errors.New("use a credential-free HTTPS URL or SSH remote")
		}
		if _, password := u.User.Password(); password {
			return empty, "", errors.New("use Git credentials outside the remote URL")
		}
	}
	// Keep HEAD, FETCH_HEAD, the index and all tracking refs in the user's checkout untouched.
	dir, err := os.MkdirTemp("", "kiki-project-*")
	if err != nil {
		return empty, "", err
	}
	defer os.RemoveAll(dir)
	if err = projectGit(ctx, "init", "--bare", "--quiet", dir).Run(); err != nil {
		return empty, "", errors.New("cannot initialize temporary Git repository")
	}
	protocols := "https:ssh"
	if filepath.IsAbs(target) {
		protocols = "file"
	}
	fetch := projectGit(ctx, "-C", dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--depth=1", "--", target, ref)
	fetch.Env = append(fetch.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="+protocols)
	if err = fetch.Run(); err != nil {
		return empty, "", errors.New("Git fetch failed; check remote, authentication and ref")
	}
	return Read(ctx, dir, "FETCH_HEAD", file)
}

func Read(ctx context.Context, repo, revision, file string) (File, string, error) {
	var config File
	if !gitRevision.MatchString(revision) || strings.Contains(revision, "..") || path.Clean(file) != file || strings.HasPrefix(file, "/") || strings.HasPrefix(file, "..") || strings.ContainsAny(file, ":\\\n\r") || !strings.HasSuffix(file, ".yml") {
		return config, "", errors.New("invalid project file or Git revision")
	}
	git := func(args ...string) *exec.Cmd {
		return projectGit(ctx, append([]string{"--no-pager", "-C", repo}, args...)...)
	}
	out, err := git("rev-parse", "--verify", "--end-of-options", revision+"^{commit}").Output()
	if err != nil {
		return config, "", errors.New("Git revision not found")
	}
	sha := strings.TrimSpace(string(out))
	if !Commit.MatchString(sha) {
		return config, "", errors.New("unexpected commit identifier")
	}
	cmd := git("cat-file", "blob", sha+":"+file)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return config, "", err
	}
	if err = cmd.Start(); err != nil {
		return config, "", err
	}
	data, err := io.ReadAll(io.LimitReader(stdout, 1<<20+1))
	stdout.Close()
	if cmd.Wait() != nil || err != nil || len(data) > 1<<20 {
		return config, "", errors.New("missing or oversized project file")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(config.Title) == "" || len(config.Blocks) == 0 || len(config.Blocks) > 50 {
		return config, "", errors.New("project requires a title and 1–50 builder blocks")
	}
	return config, sha, nil
}
