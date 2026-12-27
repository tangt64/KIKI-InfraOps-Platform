package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var inventoryLock sync.Mutex
var inventoryName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

func inventoryNames() []string {
	names := []string{}
	for _, name := range strings.Split(setting("ALLOWED_INVENTORIES", "lab,prod"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func inventoryPath(name string) (string, error) {
	root, err := filepath.Abs("inventories")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, name, "hosts.yml")
	// Resolve the existing parent and file to reject symlink escapes.
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if os.IsNotExist(err) {
		parent = filepath.Dir(path)
	} else if err != nil {
		return "", err
	}
	if resolved, e := filepath.EvalSymlinks(path); e == nil {
		path = resolved
	} else if os.IsNotExist(e) {
		path = filepath.Join(parent, "hosts.yml")
	} else {
		return "", e
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", os.ErrPermission
	}
	return path, nil
}

func writeInventory(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".hosts-*.yml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (a *accounts) serveInventory(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/settings/inventories"
	if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	if r.Method != "GET" && r.Method != "PUT" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	hostEdit := len(parts) == 2 && parts[1] == "hosts" && r.Method == "PUT"
	if r.URL.Path != prefix && len(parts) != 1 && !hostEdit {
		return false
	}
	if _, ok := a.authorize(w, r, r.Method == "PUT"); !ok {
		return true
	}
	if r.URL.Path == prefix {
		if r.Method != "GET" {
			return false
		}
		writeJSON(w, 200, map[string]any{"inventories": inventoryNames(), "default_inventory": setting("DEFAULT_INVENTORY", "lab")})
		return true
	}
	name := parts[0]
	allowed := false
	for _, item := range inventoryNames() {
		if name == item {
			allowed = true
			break
		}
	}
	if !allowed || !inventoryName.MatchString(name) || name == "." || name == ".." {
		authError(w, 404, "Inventory not found")
		return true
	}
	inventoryLock.Lock()
	defer inventoryLock.Unlock()
	path, err := inventoryPath(name)
	if err != nil {
		authError(w, 400, "Invalid inventory path")
		return true
	}
	if hostEdit {
		editInventoryHost(w, r, path, name)
		return true
	}
	if r.Method == "GET" {
		content, err := os.ReadFile(path)
		if err != nil {
			authError(w, 404, "Inventory file not found")
			return true
		}
		writeJSON(w, 200, map[string]string{"name": name, "path": path, "content": string(content)})
		return true
	}
	var input struct {
		Content string `json:"content"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if json.NewDecoder(r.Body).Decode(&input) != nil || input.Content == "" {
		authError(w, 422, "Invalid inventory content")
		return true
	}
	content := strings.TrimSpace(input.Content) + "\n"
	var document map[string]any
	if yaml.Unmarshal([]byte(content), &document) != nil {
		authError(w, 400, "Invalid inventory YAML")
		return true
	}
	if _, ok := document["all"]; !ok {
		authError(w, 400, "Inventory YAML must contain top-level 'all'")
		return true
	}
	if err := writeInventory(path, []byte(content)); err != nil {
		authError(w, 500, "Inventory write failed")
		return true
	}
	writeJSON(w, 200, map[string]string{"name": name, "path": path, "content": content})
	return true
}
