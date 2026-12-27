package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type artifactTree struct {
	Name     string          `json:"name"`
	Path     string          `json:"path"`
	Type     string          `json:"type"`
	Children []*artifactTree `json:"children,omitempty"`
}

func artifactFileList(dir string) []string {
	files := []string{}
	for _, name := range []string{"site.yml", "playbook.yml"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	_ = filepath.WalkDir(filepath.Join(dir, "roles"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			rel, e := filepath.Rel(dir, path)
			if e == nil {
				files = append(files, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(files)
	return files
}

func buildArtifactTree(files []string) []*artifactTree {
	root := &artifactTree{}
	for _, file := range files {
		current := root
		parts := strings.Split(file, "/")
		for i, part := range parts {
			var next *artifactTree
			for _, child := range current.Children {
				if child.Name == part {
					next = child
					break
				}
			}
			if next == nil {
				kind := "dir"
				if i == len(parts)-1 {
					kind = "file"
				}
				next = &artifactTree{Name: part, Path: strings.Join(parts[:i+1], "/"), Type: kind}
				current.Children = append(current.Children, next)
			}
			current = next
		}
	}
	var sortTree func(*artifactTree)
	sortTree = func(node *artifactTree) {
		sort.Slice(node.Children, func(i, j int) bool {
			a, b := node.Children[i], node.Children[j]
			if a.Type != b.Type {
				return a.Type == "dir"
			}
			return a.Name < b.Name
		})
		for _, child := range node.Children {
			sortTree(child)
		}
	}
	sortTree(root)
	if root.Children == nil {
		return []*artifactTree{}
	}
	return root.Children
}

type diagramBuilder struct {
	Nodes, Edges []map[string]string
	IDs          map[string]string
}

func (d *diagramBuilder) node(key, label, kind, path string) string {
	if id, ok := d.IDs[key]; ok {
		return id
	}
	id := fmt.Sprintf("n%d", len(d.Nodes))
	d.IDs[key] = id
	d.Nodes = append(d.Nodes, map[string]string{"id": id, "label": label, "type": kind, "path": path})
	return id
}
func (d *diagramBuilder) edge(source, target, label string) {
	for _, edge := range d.Edges {
		if edge["source"] == source && edge["target"] == target && edge["label"] == label {
			return
		}
	}
	d.Edges = append(d.Edges, map[string]string{"source": source, "target": target, "label": label})
}
func yamlItems(value any) []map[string]any {
	if item, ok := value.(map[string]any); ok {
		return []map[string]any{item}
	}
	result := []map[string]any{}
	if items, ok := value.([]any); ok {
		for _, item := range items {
			if row, ok := item.(map[string]any); ok {
				result = append(result, row)
			}
		}
	}
	return result
}
func artifactYAML(path string) []map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var value any
	if yaml.Unmarshal(data, &value) != nil {
		return nil
	}
	return yamlItems(value)
}
func fieldName(value any, fallback string) string {
	if value == nil || value == "" {
		return fallback
	}
	return fmt.Sprint(value)
}
func (d *diagramBuilder) role(dir, name, id string) {
	if !inventoryName.MatchString(name) || name == "." || name == ".." {
		return
	}
	rolePath := "roles/" + name + "/"
	for _, kind := range []string{"defaults", "vars", "handlers", "tasks"} {
		rel := rolePath + kind + "/main.yml"
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if _, err := os.Stat(path); err != nil {
			continue
		}
		fileID := d.node(rel, rel, kind, rel)
		d.edge(id, fileID, kind)
		if kind != "tasks" && kind != "handlers" {
			continue
		}
		itemKind := "task"
		if kind == "handlers" {
			itemKind = "handler"
		}
		for _, item := range artifactYAML(path) {
			name := fieldName(item["name"], itemKind)
			taskID := d.node(rel+":"+itemKind+":"+name, name, itemKind, rel)
			d.edge(fileID, taskID, itemKind)
			if kind == "tasks" {
				for _, key := range []string{"ansible.builtin.template", "template"} {
					values, _ := item[key].(map[string]any)
					if source, ok := values["src"].(string); ok {
						templatePath := rolePath + "templates/" + source
						templateID := d.node(templatePath, templatePath, "template", templatePath)
						d.edge(taskID, templateID, "template")
					}
				}
				notify := []string{}
				switch value := item["notify"].(type) {
				case string:
					notify = []string{value}
				case []any:
					for _, n := range value {
						notify = append(notify, fmt.Sprint(n))
					}
				}
				for _, name := range notify {
					if handler, ok := d.IDs[rolePath+"handlers/main.yml:handler:"+name]; ok {
						d.edge(taskID, handler, "notify")
					}
				}
			}
		}
	}
	for _, file := range artifactFileList(dir) {
		if strings.HasPrefix(file, rolePath+"templates/") {
			d.edge(id, d.node(file, file, "template", file), "template")
		}
	}
}
func artifactDiagram(dir, id string) map[string]any {
	files := artifactFileList(dir)
	d := diagramBuilder{Nodes: []map[string]string{}, Edges: []map[string]string{}, IDs: map[string]string{}}
	entry := "site.yml"
	if _, err := os.Stat(filepath.Join(dir, entry)); err != nil {
		entry = "playbook.yml"
	}
	if _, err := os.Stat(filepath.Join(dir, entry)); err == nil {
		entryID := d.node(entry, entry, "playbook", entry)
		for _, play := range artifactYAML(filepath.Join(dir, entry)) {
			target := fieldName(play["hosts"], "target")
			d.edge(d.node("target:"+target, "target: "+target, "target", ""), entryID, "runs")
			if roles, ok := play["roles"].([]any); ok {
				for _, role := range roles {
					name := ""
					switch value := role.(type) {
					case string:
						name = value
					case map[string]any:
						name = fieldName(value["role"], fieldName(value["name"], ""))
					}
					if name != "" {
						roleID := d.node("role:"+name, "role: "+name, "role", "roles/"+name)
						d.edge(entryID, roleID, "uses")
						d.role(dir, name, roleID)
					}
				}
			}
			for _, task := range yamlItems(play["tasks"]) {
				name := fieldName(task["name"], "task")
				d.edge(entryID, d.node(entry+":task:"+name, name, "task", entry), "task")
			}
		}
	}
	lines := []string{"flowchart TD"}
	clean := func(value string) string {
		return boundText(strings.NewReplacer("[", "(", "]", ")", "\"", "'", "\n", " ").Replace(value), 120)
	}
	for _, node := range d.Nodes {
		lines = append(lines, "  "+node["id"]+"["+clean(node["label"])+"]")
	}
	for _, edge := range d.Edges {
		lines = append(lines, "  "+edge["source"]+" -->|"+clean(edge["label"])+"| "+edge["target"])
	}
	if len(d.Nodes) == 0 {
		lines = append(lines, "  empty[No generated Ansible files yet]")
	}
	return map[string]any{"job_id": id, "files": files, "tree": buildArtifactTree(files), "nodes": d.Nodes, "edges": d.Edges, "mermaid": strings.Join(lines, "\n"), "sequence": artifactSequence(dir, entry)}
}
func (a *accounts) serveArtifacts(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/api/jobs/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	if len(parts) != 3 || parts[1] != "artifacts" || parts[2] != "tree" && parts[2] != "diagram" {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	id := parts[0]
	if !inventoryName.MatchString(id) || id == "." || id == ".." {
		authError(w, 404, "Job not found")
		return true
	}
	var exists bool
	if err := a.roles.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM jobs WHERE job_id=$1)", id).Scan(&exists); err != nil || !exists {
		authError(w, 404, "Job not found")
		return true
	}
	result := artifactDiagram(filepath.Join(setting("DATA_DIR", "data"), "jobs", id), id)
	if parts[2] == "tree" {
		result = map[string]any{"job_id": id, "files": result["files"], "tree": result["tree"]}
	}
	writeJSON(w, 200, result)
	return true
}
