package main

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var pluginLookup = regexp.MustCompile(`(?:lookup|query|q)\s*\(\s*['"]([\w.]+)['"]`)
var dynamicPluginLookup = regexp.MustCompile(`(?:lookup|query|q)\s*\(\s*([a-zA-Z_]\w*)(?:\s*[,)]|\s*\[)`)
var dynamicPluginFilter = regexp.MustCompile(`\|\s*map\s*\(\s*([a-zA-Z_]\w*)\s*[,)]`)
var pluginFilter = regexp.MustCompile(`\|\s*([\w.]+)`)
var pluginTemplate = regexp.MustCompile(`(?s)\{[{%](.*?)[}%]\}`)

func localPluginFiles(dir string) map[string]string {
	sources := map[string]string{}
	kinds := map[string]string{"filter_plugins": "filter", "lookup_plugins": "lookup", "action_plugins": "module", "library": "module", "filter": "filter", "lookup": "lookup", "modules": "module"}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || filepath.Ext(path) != ".py" {
			return nil
		}
		kind := kinds[filepath.Base(filepath.Dir(path))]
		if kind == "" {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		key := kind + ":" + strings.TrimSuffix(entry.Name(), ".py")
		if _, duplicate := sources[key]; duplicate {
			sources[key] = "여러 후보 파일"
		} else {
			sources[key] = filepath.ToSlash(rel)
		}
		return nil
	})
	return sources
}

// Static plan: explicit play phases and referenced modules; dynamic includes are labeled.
func artifactSequence(dir, entry string) []map[string]string {
	steps := []map[string]string{}
	add := func(kind, label, plugin string) {
		steps = append(steps, map[string]string{"kind": kind, "label": label, "plugin": plugin})
	}
	activeRoles := map[string]bool{}
	sources := localPluginFiles(dir)
	var tasks func([]map[string]any, string, string)
	tasks = func(items []map[string]any, kind, sourcePath string) {
		for _, t := range items {
			keys := []string{}
			for k := range t {
				if strings.Contains(k, ".") || k == "action" || k == "local_action" || k == "include_role" || k == "import_role" || k == "include_tasks" || k == "import_tasks" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			plugin := strings.Join(keys, ", ")
			if plugin == "" {
				plugin = "모듈 확인 필요"
			}
			label := fieldName(t["name"], plugin)
			add(kind, label, plugin)
			steps[len(steps)-1]["task_path"] = sourcePath
			if t["when"] != nil {
				steps[len(steps)-1]["condition"] = fieldName(t["when"], "")
			}
			if vars, ok := t["vars"].(map[string]any); ok {
				if owner, ok := vars["kiki_dynamic_action_task"].(string); ok {
					steps = append(steps, map[string]string{"kind": "dynamic action", "label": owner, "owner": owner})
				}
			}
			seen := map[string]bool{}
			addPlugin := func(kind, name string) {
				key := kind + ":" + name
				if seen[key] {
					return
				}
				seen[key] = true
				source := sources[key]
				if source == "" && strings.Contains(name, ".") && !strings.HasPrefix(name, "ansible.builtin.") && !strings.HasPrefix(name, "ansible.legacy.") {
					source = "컬렉션 참조"
				}
				steps = append(steps, map[string]string{"kind": kind + " plugin", "label": name, "plugin": name, "source": source})
			}
			for key := range t {
				if sources["module:"+key] != "" {
					addPlugin("module", key)
				}
			}
			for _, expression := range pluginTemplate.FindAllStringSubmatch(fmt.Sprint(t), -1) {
				for _, match := range dynamicPluginLookup.FindAllStringSubmatch(expression[1], -1) {
					steps = append(steps, map[string]string{"kind": "dynamic lookup", "label": match[1], "owner": label, "task_path": sourcePath})
				}
				for _, match := range dynamicPluginFilter.FindAllStringSubmatch(expression[1], -1) {
					steps = append(steps, map[string]string{"kind": "dynamic filter", "label": match[1], "owner": label, "task_path": sourcePath})
				}
				for _, match := range pluginLookup.FindAllStringSubmatch(expression[1], -1) {
					addPlugin("lookup", match[1])
				}
				for _, match := range pluginFilter.FindAllStringSubmatch(expression[1], -1) {
					addPlugin("filter", match[1])
				}
			}
			for _, key := range []string{"ansible.builtin.include_role", "ansible.builtin.import_role", "include_role", "import_role"} {
				if args, ok := t[key].(map[string]any); ok {
					name := fieldName(args["name"], "")
					if inventoryName.MatchString(name) && name != "." && name != ".." && !activeRoles[name] {
						activeRoles[name] = true
						add("role", name, "")
						tasks(artifactYAML(filepath.Join(dir, "roles", name, "tasks", "main.yml")), "role task", "roles/"+name+"/tasks/main.yml")
						tasks(artifactYAML(filepath.Join(dir, "roles", name, "handlers", "main.yml")), "handler (조건부)", "roles/"+name+"/handlers/main.yml")
						delete(activeRoles, name)
					}
				}
			}
			for _, phase := range []string{"block", "rescue", "always"} {
				if t[phase] != nil {
					tasks(yamlItems(t[phase]), kind+" / "+phase, sourcePath)
				}
			}
		}
	}
	for i, p := range artifactYAML(filepath.Join(dir, entry)) {
		add("play", fmt.Sprintf("Play %d · %s", i+1, fieldName(p["hosts"], "target")), "")
		if p["gather_facts"] != false {
			add("facts", "Gather facts", "ansible.builtin.setup")
		}
		tasks(yamlItems(p["pre_tasks"]), "pre_task", entry)
		if roles, ok := p["roles"].([]any); ok {
			for _, r := range roles {
				name := ""
				switch v := r.(type) {
				case string:
					name = v
				case map[string]any:
					name = fieldName(v["role"], "")
				}
				if name == "" {
					continue
				}
				add("role", name, "")
				if inventoryName.MatchString(name) && name != "." && name != ".." {
					tasks(artifactYAML(filepath.Join(dir, "roles", name, "tasks", "main.yml")), "role task", "roles/"+name+"/tasks/main.yml")
				}
			}
		}
		tasks(yamlItems(p["tasks"]), "task", entry)
		tasks(yamlItems(p["post_tasks"]), "post_task", entry)
		tasks(yamlItems(p["handlers"]), "handler (조건부)", entry)
	}
	return steps
}
