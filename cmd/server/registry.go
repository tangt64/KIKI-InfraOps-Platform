package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var accessName = regexp.MustCompile(`^[A-Za-z0-9_.:@/-]+$`)

func managedRoot() string {
	return setting("WORK_DIR", filepath.Join(setting("DATA_DIR", "data"), "agent-work"))
}

func registeredConfigPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errors.New("Configuration path unavailable")
	}
	for _, root := range []string{managedRoot(), "/app"} {
		base, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(real, resolved)
		if err == nil && filepath.IsLocal(rel) {
			return resolved, nil
		}
	}
	return "", errors.New("Configuration path must be under WORK_DIR or /app")
}

func managedConfig(directory, stem, suffix, content string) (string, error) {
	root, err := filepath.Abs(managedRoot())
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, directory)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return "", errors.New("Invalid managed configuration directory")
	}
	file, err := os.CreateTemp(dir, stem+"-*"+suffix)
	if err != nil {
		return "", err
	}
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if _, err = file.WriteString(content); err != nil {
		file.Close()
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	return file.Name(), nil
}

func (a *accounts) serveRegistry(w http.ResponseWriter, r *http.Request) bool {
	browser := strings.HasPrefix(r.URL.Path, "/console/api/")
	cli := strings.HasPrefix(r.URL.Path, "/api/v1/")
	if !browser && !cli {
		return false
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/console/api/"), "/api/v1/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	kind := strings.Join(parts[:2], "/")
	table, key := "", ""
	switch kind {
	case "k8s/clusters":
		table, key = "k8s_clusters", "cluster"
	case "openstack/clouds":
		table, key = "openstack_clouds", "cloud"
	case "logops/servers":
		table, key = "managed_servers", "server"
	default:
		return false
	}
	create := len(parts) == 2 && r.Method == "POST"
	remove := len(parts) == 3 && (cli && r.Method == "DELETE" || browser && parts[2] == "delete" && r.Method == "POST")
	if !create && !remove {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	input := map[string]string{}
	lists := map[string][]string{}
	if browser {
		if err := r.ParseMultipartForm(8 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			authError(w, 400, "Invalid registry form")
			return true
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		for k := range r.Form {
			input[k] = strings.TrimSpace(r.FormValue(k))
		}
		for _, k := range []string{"labels", "tags"} {
			for _, value := range strings.Split(strings.ReplaceAll(input[k], ",", "\n"), "\n") {
				if value = strings.TrimSpace(value); value != "" {
					lists[k] = append(lists[k], value)
				}
			}
		}
	} else if create {
		var raw map[string]any
		if json.NewDecoder(r.Body).Decode(&raw) != nil {
			authError(w, 422, "Invalid registry request")
			return true
		}
		for k, value := range raw {
			switch v := value.(type) {
			case string:
				input[k] = strings.TrimSpace(v)
			case float64:
				input[k] = strconv.FormatFloat(v, 'f', -1, 64)
			case []any:
				for _, item := range v {
					if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
						lists[k] = append(lists[k], strings.TrimSpace(text))
					}
				}
			}
		}
	}
	name := input["name"]
	if remove && cli {
		name = parts[2]
	}
	if !inventoryName.MatchString(name) || name == "." || name == ".." || len(name) > 80 {
		authError(w, 400, "Invalid registry name")
		return true
	}
	ctx := r.Context()
	result := map[string]any{"name": name}
	if remove {
		changed, err := a.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE name=?", name)
		if err != nil {
			authError(w, 503, "Registry unavailable")
			return true
		}
		count, _ := changed.RowsAffected()
		if count == 0 {
			authError(w, 404, "Registry entry not found")
			return true
		}
		result["deleted"] = true
	} else {
		timestamp := timestamp(time.Now())
		fields := []string{}
		args := []any{name}
		if key == "server" {
			port := 22
			if input["port"] != "" {
				var err error
				port, err = strconv.Atoi(input["port"])
				if err != nil {
					port = 0
				}
			}
			if input["host"] == "" || port < 1 || port > 65535 {
				authError(w, 422, "Invalid server address or port")
				return true
			}
			group, inventory := input["group_name"], input["inventory"]
			if group == "" {
				group = "web"
			}
			if inventory == "" {
				inventory = "lab"
			}
			if !inventoryName.MatchString(group) || !inventoryName.MatchString(inventory) {
				authError(w, 422, "Invalid inventory or group")
				return true
			}
			tags := lists["tags"]
			if tags == nil {
				tags = []string{}
			}
			encoded, _ := json.Marshal(tags)
			fields = []string{"host", "port", "username", "group_name", "inventory", "tags", "notes"}
			args = append(args, input["host"], port, input["username"], group, inventory, string(encoded), input["notes"])
			result["host"] = input["host"]
			result["port"] = port
			result["group_name"] = group
			result["inventory"] = inventory
			result["tags"] = tags
		} else {
			pathField, contentField, uploadField, directory, suffix := "kubeconfig", "kubeconfig_content", "kubeconfig_upload", "kubeconfigs", ".yaml"
			if key == "cloud" {
				pathField, contentField, uploadField, directory, suffix = "clouds_file", "clouds_content", "clouds_upload", "openstack", ".yml"
			}
			config := input[contentField]
			if browser {
				if file, _, err := r.FormFile(uploadField); err == nil {
					data, e := io.ReadAll(io.LimitReader(file, 8<<20))
					file.Close()
					if e != nil {
						authError(w, 400, "Invalid upload")
						return true
					}
					if strings.TrimSpace(string(data)) != "" {
						config = string(data)
					}
				}
			}
			configPath := input[pathField]
			var err error
			if strings.TrimSpace(config) != "" {
				configPath, err = managedConfig(directory, name, suffix, config)
			} else {
				configPath, err = registeredConfigPath(configPath)
			}
			if err != nil {
				authError(w, 400, "Invalid configuration path")
				return true
			}
			labels := lists["labels"]
			if labels == nil {
				labels = []string{}
			}
			encoded, _ := json.Marshal(labels)
			if key == "cluster" {
				if input["context"] != "" && !accessName.MatchString(input["context"]) || input["namespace"] != "" && !inventoryName.MatchString(input["namespace"]) {
					authError(w, 400, "Invalid Kubernetes context")
					return true
				}
				fields = []string{"kubeconfig", "context", "namespace", "labels", "notes"}
				args = append(args, configPath, input["context"], input["namespace"], string(encoded), input["notes"])
			} else {
				cloud := input["cloud"]
				if cloud == "" {
					cloud = name
				}
				for _, value := range []string{cloud, input["region"], input["interface"]} {
					if value != "" && !accessName.MatchString(value) {
						authError(w, 400, "Invalid OpenStack access settings")
						return true
					}
				}
				fields = []string{"clouds_file", "cloud", "region", "interface", "labels", "notes"}
				args = append(args, configPath, cloud, input["region"], input["interface"], string(encoded), input["notes"])
			}
			result[pathField] = configPath
			result["labels"] = labels
		}
		columns := append([]string{"name"}, fields...)
		columns = append(columns, "created_at", "updated_at")
		args = append(args, timestamp, timestamp)
		placeholders := make([]string, len(args))
		for i := range placeholders {
			placeholders[i] = "?"
		}
		updates := []string{}
		for _, field := range append(fields, "updated_at") {
			updates = append(updates, field+"=excluded."+field)
		}
		if _, err := a.db.ExecContext(ctx, "INSERT INTO "+table+"("+strings.Join(columns, ",")+") VALUES("+strings.Join(placeholders, ",")+") ON CONFLICT(name) DO UPDATE SET "+strings.Join(updates, ","), args...); err != nil {
			authError(w, 503, "Registry write failed")
			return true
		}
	}
	// The account history uses the same user IDs as the original agent database.
	var uid int
	if a.db.QueryRowContext(ctx, "SELECT id FROM users WHERE username=?", user).Scan(&uid) == nil {
		action := "register"
		if remove {
			action = "delete"
		}
		_, _ = a.db.ExecContext(ctx, "INSERT INTO command_logs(user_id,command_type,prompt,target,created_at) VALUES(?,?,?,?,?)", uid, parts[0]+"-"+action+"-"+key, name, parts[0], timestamp(time.Now()))
	}
	if browser {
		if remove {
			writeJSON(w, 200, map[string]any{"ok": true, "result": result})
		} else {
			writeJSON(w, 200, map[string]any{"ok": true, "result": map[string]any{key: result}})
		}
	} else if remove {
		writeJSON(w, 200, result)
	} else {
		writeJSON(w, 200, map[string]any{key: result})
	}
	return true
}
