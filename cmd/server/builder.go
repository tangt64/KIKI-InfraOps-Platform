package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var builderSystemdUnit = regexp.MustCompile(`^[a-zA-Z0-9_.@:-]+\.(service|socket|target|mount|timer)$`)

type builderBlock struct {
	Module  string         `json:"module"`
	Role    string         `json:"role"`
	Value   string         `json:"value"`
	Options map[string]any `json:"options,omitempty"`
}
type builderInput struct {
	Title     string         `json:"title"`
	Inventory string         `json:"inventory"`
	Group     string         `json:"group"`
	Blocks    []builderBlock `json:"blocks"`
	Request   string         `json:"request,omitempty"`
	Answer    string         `json:"answer,omitempty"`
	KindDraft string         `json:"kind_draft,omitempty"`
	owner     string
	schema    func(string) (ansibleModuleSchema, error)
}

type builderOptionError struct {
	module, option, rule string
}

func (e *builderOptionError) Error() string {
	return fmt.Sprintf("%s.%s: %s", e.module, e.option, e.rule)
}

func builderAbsolutePath(block builderBlock, option string) error {
	if strings.TrimSpace(block.Value) == "" {
		return &builderOptionError{block.Module, option, "required; use the absolute path provided by the user"}
	}
	if !strings.HasPrefix(block.Value, "/") {
		return &builderOptionError{block.Module, option, "must be an absolute path starting with /"}
	}
	return nil
}

func builderYAML(input builderInput) (generationResult, error) {
	result := generationResult{Summary: "시각적 빌더 생성"}
	if strings.TrimSpace(input.Title) == "" || len(input.Title) > 255 || !inventoryName.MatchString(input.Group) || input.Group == "all" || input.Group == "." || input.Group == ".." || len(input.Blocks) == 0 || len(input.Blocks) > 50 {
		return result, errors.New("invalid builder input")
	}
	tasks := []map[string]any{}
	roles := map[string][]map[string]any{}
	pluginRoles := map[string]bool{}
	extraFiles := []generatedFile{}
	lastRole := ""
	var documentErrors builderDocumentErrors
	for i, b := range input.Blocks {
		priorIssues := len(documentErrors)
		manualModule := input.Request == "" && input.schema != nil && catalogModuleName.MatchString(b.Module)
		if b.Options != nil && b.Module != "stat" && !catalogBuilderModules[b.Module] && !manualModule {
			return result, &builderOptionError{b.Module, "options", "use the block's value field for this module"}
		}
		if len(b.Value) > 500 || strings.ContainsAny(b.Value, "{}\r\n\x00") {
			return result, &builderOptionError{b.Module, "value", "must be a literal string up to 500 bytes without templates, line breaks or NUL"}
		}
		name := fmt.Sprintf("Block %02d · %s", i+1, b.Module)
		task := map[string]any{"name": name}
		sequence := []map[string]any{task}
		switch b.Module {
		case "http_health":
			port, err := strconv.Atoi(b.Value)
			if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != b.Value {
				return result, &builderOptionError{b.Module, "port", "1~65535 사이의 포트 번호가 필요합니다."}
			}
			// Never expose response bodies or follow redirects beyond loopback.
			task["ansible.builtin.uri"] = map[string]any{"url": "http://127.0.0.1:" + b.Value + "/health", "method": "GET", "follow_redirects": "none", "use_proxy": false, "use_netrc": false, "timeout": 4, "return_content": false}
			task["no_log"] = true
			task["register"] = "kiki_http_probe"
			task["failed_when"] = false
			task["when"] = "not ansible_check_mode"
			sequence = append(sequence, map[string]any{"name": name + " · HTTP 200", "when": "not ansible_check_mode", "ansible.builtin.assert": map[string]any{
				"that":        []string{"kiki_http_probe.status | default(-1) | int == 200"},
				"fail_msg":    "HTTP health failed port=" + b.Value + " status={{ kiki_http_probe.status | default(-1) | int }}",
				"success_msg": "HTTP health passed port=" + b.Value + " status=200",
			}})
		case "setup":
			filter := b.Value
			if filter == "" {
				filter = "ansible_hostname"
			}
			task["ansible.builtin.setup"] = map[string]string{"filter": filter}
		case "debug":
			task["ansible.builtin.debug"] = map[string]string{"msg": b.Value}
		case "lookup":
			task["ansible.builtin.debug"] = map[string]string{"msg": "{{ lookup('ansible.builtin.first_found', {'files': ['main.yml'], 'paths': [role_path + '/tasks']}) | basename }}"}
			if b.Role == "" {
				return result, errors.New("lookup block requires a role")
			}
		case "dynamic_lookup":
			if b.Role == "" {
				return result, errors.New("dynamic lookup block requires a role")
			}
			pluginRoles[b.Role] = true
			task["vars"] = map[string]string{"kiki_lookup_name": "{{ 'kiki_role_member' if inventory_hostname in ansible_play_hosts else 'kiki_role_other' }}"}
			task["ansible.builtin.debug"] = map[string]string{"msg": "{{ lookup(kiki_lookup_name) }}"}
		case "dynamic_filter", "dynamic_action", "nested_plugins":
			if b.Role == "" || !inventoryName.MatchString(b.Role) || b.Role == "." || b.Role == ".." {
				return result, errors.New("dynamic plugin block requires a valid role")
			}
			files, err := builderDynamicPlugin(task, b)
			if err != nil {
				return result, err
			}
			extraFiles = append(extraFiles, files...)
		case "stat", "ansible.builtin.stat", "ansible.builtin.mount_facts", "community.general.systemd_info":
			if b.Module == "stat" {
				b.Module = "ansible.builtin.stat"
			}
			options, err := documentedOptions(b)
			if err != nil {
				return result, err
			}
			task[b.Module] = options
		case "ping", "package_facts", "service_facts":
			task["ansible.builtin."+b.Module] = map[string]string{}
		case "find":
			if err := builderAbsolutePath(b, "paths"); err != nil {
				return result, err
			}
			task["ansible.builtin.find"] = map[string]any{"paths": []string{b.Value}, "recurse": false}
		case "ansible.builtin.find":
			options := make(map[string]any, len(b.Options)+1)
			options["recurse"] = false
			for key, value := range b.Options {
				switch key {
				case "paths", "file_type", "recurse", "follow":
					options[key] = value
				default:
					return result, &builderOptionError{b.Module, "options", "only paths, file_type, recurse and follow are supported by the builder"}
				}
			}
			task[b.Module] = options
		case "assert":
			task["ansible.builtin.assert"] = map[string]any{"that": []string{"inventory_hostname is defined"}, "quiet": true}
		case "pause":
			task["ansible.builtin.pause"] = map[string]int{"seconds": 5}
		case "wait_for_connection":
			task["ansible.builtin.wait_for_connection"] = map[string]int{"timeout": 30}
		case "file", "slurp", "include_vars":
			option := map[string]string{"file": "path", "slurp": "src", "include_vars": "file"}[b.Module]
			if err := builderAbsolutePath(b, option); err != nil {
				return result, err
			}
			switch b.Module {
			case "file":
				task["ansible.builtin.file"] = map[string]string{"path": b.Value, "state": "directory"}
			case "slurp":
				task["ansible.builtin.slurp"] = map[string]string{"src": b.Value}
				task["no_log"] = true
			case "include_vars":
				task["ansible.builtin.include_vars"] = map[string]string{"file": b.Value}
				task["no_log"] = true
			}
		case "set_fact":
			task["ansible.builtin.set_fact"] = map[string]string{"kiki_builder_value": b.Value}
		case "getent":
			if b.Value != "passwd" && b.Value != "group" && b.Value != "hosts" {
				return result, &builderOptionError{b.Module, "database", "must be passwd, group, or hosts"}
			}
			task["ansible.builtin.getent"] = map[string]string{"database": b.Value}
			task["no_log"] = true
		case "gather_facts", "group_by":
			args := map[string]string{}
			if b.Module == "group_by" {
				args["key"] = "kiki_os_{{ ansible_facts.os_family | default('unknown') }}"
			}
			task["ansible.builtin."+b.Module] = args
		case "package":
			if strings.TrimSpace(b.Value) == "" {
				return result, &builderOptionError{b.Module, "name", "required package name"}
			}
			task["ansible.builtin.package"] = map[string]string{"name": b.Value, "state": "present"}
		case "service":
			if strings.TrimSpace(b.Value) == "" {
				return result, &builderOptionError{b.Module, "name", "required service name"}
			}
			task["ansible.builtin.service"] = map[string]string{"name": b.Value, "state": "started"}
		default:
			if !manualModule || b.Value != "" {
				return result, errors.New("unsupported module")
			}
			options, err := documentedOptions(b)
			if err != nil {
				return result, err
			}
			task[b.Module] = options
			task["no_log"] = true
		}
		for module, options := range task {
			if input.schema == nil || (!catalogBuilderModules[module] && !(manualModule && module == b.Module)) {
				continue
			}
			schema, err := input.schema(module)
			if err != nil {
				return result, err
			}
			issues, err := validateBuilderSchema(i, module, options, schema)
			if err != nil {
				return result, err
			}
			documentErrors = append(documentErrors, issues...)
		}
		if b.Module == "ansible.builtin.find" && len(documentErrors) == priorIssues {
			if err := checkBuilderFindPaths(task[b.Module].(map[string]any)); err != nil {
				return result, err
			}
		}
		if b.Role == "" {
			tasks = append(tasks, sequence...)
			lastRole = ""
			continue
		}
		if !inventoryName.MatchString(b.Role) || b.Role == "." || b.Role == ".." {
			return result, errors.New("invalid role name")
		}
		if lastRole != b.Role {
			if _, exists := roles[b.Role]; exists {
				return result, errors.New("role blocks must be contiguous")
			}
			tasks = append(tasks, map[string]any{"name": "Include role · " + b.Role, "ansible.builtin.include_role": map[string]string{"name": b.Role}})
		}
		roles[b.Role] = append(roles[b.Role], sequence...)
		lastRole = b.Role
	}
	if len(documentErrors) != 0 {
		return result, documentErrors
	}
	data, err := yaml.Marshal([]map[string]any{{"name": input.Title, "hosts": input.Group, "gather_facts": false, "tasks": tasks}})
	if err != nil {
		return result, err
	}
	result.YAML = "---\n" + string(data)
	if len(roles) > 0 {
		result.Files = append(result.Files, generatedFile{Path: "site.yml", Content: result.YAML})
		for name, items := range roles {
			data, err = yaml.Marshal(items)
			if err != nil {
				return result, err
			}
			result.Files = append(result.Files, generatedFile{Path: "roles/" + name + "/tasks/main.yml", Content: "---\n" + string(data)})
			if pluginRoles[name] {
				for _, plugin := range []string{"kiki_role_member", "kiki_role_other"} {
					source := "from ansible.plugins.lookup import LookupBase\n\n\nclass LookupModule(LookupBase):\n    def run(self, terms, variables=None, **kwargs):\n        return [\"lookup completed\"]\n"
					result.Files = append(result.Files, generatedFile{Path: "roles/" + name + "/lookup_plugins/" + plugin + ".py", Content: source})
				}
			}
		}
		seen := map[string]bool{}
		for _, file := range extraFiles {
			if !seen[file.Path] {
				result.Files = append(result.Files, file)
				seen[file.Path] = true
			}
		}
	}
	return result, nil
}
func (a *accounts) serveBuilder(w http.ResponseWriter, r *http.Request) bool {
	preview := r.URL.Path == "/api/jobs/builder/plan"
	draft := r.URL.Path == "/api/jobs/builder/preview"
	if a.roles == nil || r.Method != "POST" || (r.URL.Path != "/api/jobs/builder" && !preview && !draft) {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var in builderInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		authError(w, 400, "Invalid builder payload")
		return true
	}
	allowed := false
	for _, name := range inventoryNames() {
		if name == in.Inventory {
			allowed = true
		}
	}
	if !allowed {
		authError(w, 400, "Invalid inventory")
		return true
	}
	in.schema = builderSchemaLoader(r.Context())
	if preview {
		in.owner = user
		serveBuilderPlan(w, r, in)
		return true
	}
	in.Request = ""
	result, err := builderYAML(in)
	if err != nil {
		authError(w, 422, err.Error())
		return true
	}
	if draft {
		writeJSON(w, 200, map[string]string{"yaml": result.YAML})
		return true
	}
	if !a.inventoryAccess(w, r, user, in.Inventory, "validate") {
		return true
	}
	token, err := randomHex(4)
	if err != nil {
		authError(w, 500, "Job creation failed")
		return true
	}
	id := "job-" + time.Now().UTC().Format("20060102150405") + "-" + token
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	if err = os.MkdirAll(dir, 0700); err != nil {
		authError(w, 500, "Artifact unavailable")
		return true
	}
	if err = checkGeneratedPlaybook(r.Context(), dir, in.Inventory, in.Group, result); err != nil {
		authError(w, 422, redactText(err.Error()))
		return true
	}
	if len(result.Files) == 0 {
		result.Files = []generatedFile{{Path: "playbook.yml", Content: result.YAML}}
	}
	for _, f := range result.Files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err = os.MkdirAll(filepath.Dir(p), 0700); err == nil {
			err = os.WriteFile(p, []byte(f.Content), 0600)
		}
		if err != nil {
			authError(w, 500, "Artifact unavailable")
			return true
		}
	}
	if err = writeArtifactJSON(dir, "builder.json", in); err != nil {
		authError(w, 500, "Artifact unavailable")
		return true
	}
	j, err := scanJob(a.roles.QueryRow(r.Context(), `INSERT INTO jobs(job_id,title,prompt,inventory,group_name,constraints,status,summary,generated_yaml,validation_summary,dryrun_summary,run_summary) VALUES($1,$2,'Visual builder',$3,$4,'','GENERATED',$5,$6,'','','') RETURNING `+jobColumns, id, in.Title, in.Inventory, in.Group, result.Summary, result.YAML))
	if err != nil {
		authError(w, 503, "Job storage unavailable")
		return true
	}
	_, _ = a.roles.Exec(r.Context(), `INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web','job-builder',$2,'',$3,'completed','','')`, user, in.Group, id)
	writeJSON(w, 201, j)
	return true
}
