package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var roleSaveMutex sync.Mutex
var nonRoleName = regexp.MustCompile(`[^a-z0-9_]+`)
var repeatUnderscore = regexp.MustCompile(`_+`)

func buildRole(prompt, name, family string, variables map[string]any) (string, []generatedFile) {
	name = strings.Trim(repeatUnderscore.ReplaceAllString(nonRoleName.ReplaceAllString(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_"), "_"), "_"), "_")
	if name == "" {
		name = "kiki_role"
	}
	if name[0] >= '0' && name[0] <= '9' {
		name = "role_" + name
	}
	value := func(key string, fallback any) any {
		if v := variables[key]; v != nil && v != "" {
			return v
		}
		return fallback
	}
	scalar := func(v any) string {
		switch v.(type) {
		case bool, int, float64:
			return fmt.Sprint(v)
		default:
			return strconv.Quote(fmt.Sprint(v))
		}
	}
	pkg := value("package_name", name)
	service := value("service_name", pkg)
	port := value("service_port", 80)
	short := []rune(strings.ReplaceAll(strings.ReplaceAll(prompt, "\r", " "), "\n", " "))
	if len(short) > 180 {
		short = short[:180]
	}
	replacer := strings.NewReplacer("@NAME@", name, "@PREFIX@", name, "@SERVICE_NAME@", strings.Trim(strconv.Quote(fmt.Sprint(service)), `"`), "@SERVICE_PORT@", scalar(port), "@YAML_PACKAGE_NAME@", scalar(pkg), "@YAML_SERVICE_NAME@", scalar(service), "@YAML_MANAGE_SERVICE@", scalar(value("manage_service", true)), "@YAML_MANAGE_FIREWALL@", scalar(value("manage_firewall", false)), "@SHORT_PROMPT@", string(short), "@PROMPT@", strings.TrimSpace(prompt))
	osVars := "---\n" + name + "_package_name: " + scalar(pkg) + "\n"
	defaultVars := "---\n"
	if family == "rhel" || family == "redhat" || family == "debian" {
		defaultVars = osVars
	}
	files := []generatedFile{{"defaults/main.yml", roleDefaults}, {"tasks/main.yml", roleTasks}, {"handlers/main.yml", roleHandlers}, {"templates/" + name + ".conf.j2", roleTemplate}, {"vars/main.yml", defaultVars}, {"vars/redhat.yml", osVars}, {"vars/debian.yml", osVars}, {"meta/main.yml", roleMeta}, {"README.md", roleReadme}}
	for i := range files {
		files[i].Path = "roles/" + name + "/" + files[i].Path
		files[i].Content = replacer.Replace(files[i].Content)
	}
	return name, files
}

func saveCLIRole(files []generatedFile, force bool) ([]string, error) {
	roleSaveMutex.Lock()
	defer roleSaveMutex.Unlock()
	work, err := filepath.Abs(setting("WORK_DIR", setting("DATA_DIR", "data")))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(work, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, file := range files {
		if _, err = root.Lstat(file.Path); err == nil && !force {
			return nil, fmt.Errorf("file already exists: %s", file.Path)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	saved := []string{}
	for _, file := range files {
		if err = root.MkdirAll(filepath.Dir(file.Path), 0700); err != nil {
			return nil, err
		}
		flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if force {
			flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		}
		f, err := root.OpenFile(file.Path, flags, 0600)
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString(file.Content)
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		saved = append(saved, filepath.Join(work, file.Path))
	}
	return saved, nil
}

func (a *accounts) serveCLIRole(w http.ResponseWriter, r *http.Request) bool {
	browser := r.URL.Path == "/console/api/role-generate"
	if r.Method != "POST" || (!browser && r.URL.Path != "/api/v1/generate/role") {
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
		Prompt    string         `json:"prompt"`
		Name      string         `json:"role_name"`
		Family    string         `json:"os_family"`
		Variables map[string]any `json:"variables"`
		Save      bool           `json:"save"`
		Force     bool           `json:"force"`
		Confirm   bool           `json:"confirm"`
	}{Family: "auto"}
	if browser {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			fail(400, "Invalid form")
			return true
		}
		input.Prompt = r.FormValue("prompt")
		input.Name = r.FormValue("role_name")
		if v := r.FormValue("os_family"); v != "" {
			input.Family = v
		}
		checked := func(key string) bool {
			switch strings.ToLower(r.FormValue(key)) {
			case "1", "true", "yes", "on":
				return true
			}
			return false
		}
		input.Save = checked("save")
		input.Force = checked("force")
		input.Confirm = checked("confirm")
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		fail(422, "Invalid role request")
		return true
	}
	if strings.TrimSpace(input.Prompt) == "" {
		fail(422, "Prompt is required")
		return true
	}
	if input.Save && !input.Confirm {
		fail(400, "save requires confirm=true")
		return true
	}
	intent := detectIntent(input.Prompt, "")
	if input.Name == "" {
		input.Name, _ = intent["role_name"].(string)
	}
	if input.Family == "auto" {
		input.Family, _ = intent["os_family"].(string)
	}
	variables := map[string]any{}
	for key, v := range intent["variables"].(map[string]any) {
		variables[key] = v
	}
	for key, v := range input.Variables {
		variables[key] = v
	}
	name, files := buildRole(input.Prompt, input.Name, input.Family, variables)
	saved := []string{}
	if input.Save {
		var err error
		saved, err = saveCLIRole(files, input.Force)
		if err != nil {
			fail(400, err.Error())
			return true
		}
	}
	a.logCLI(r.Context(), user, "generate-role", input.Prompt, name)
	result := map[string]any{"role_name": name, "files": files, "saved_paths": saved, "intent": intent}
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, "result": result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}
