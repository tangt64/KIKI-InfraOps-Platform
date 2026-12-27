package main

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

func builderDynamicPlugin(task map[string]any, block builderBlock) ([]generatedFile, error) {
	prefix := "roles/" + block.Role + "/"
	if block.Module == "nested_plugins" {
		label := fmt.Sprint(task["name"])
		child := "kiki_nested_" + strings.Fields(label)[1]
		task["ansible.builtin.include_role"] = map[string]string{"name": child}
		condition := "kiki_plugin_branch is undefined or kiki_plugin_branch == 'matched'"
		executed := map[string]any{"name": label + " · matched", "when": condition}
		skipped := map[string]any{"name": label + " · alternate", "when": "not (" + condition + ")"}
		files, err := builderDynamicPlugin(executed, builderBlock{Role: child, Module: "dynamic_filter"})
		if err != nil {
			return nil, err
		}
		_, err = builderDynamicPlugin(skipped, builderBlock{Role: child, Module: "dynamic_filter"})
		if err != nil {
			return nil, err
		}
		skipped["vars"] = map[string]string{"kiki_filter_name": "kiki_upper"}
		data, err := yaml.Marshal([]map[string]any{executed, skipped})
		if err != nil {
			return nil, err
		}
		return append(files, generatedFile{Path: "roles/" + child + "/tasks/main.yml", Content: string(data)}), nil
	}
	if block.Module == "dynamic_filter" {
		task["vars"] = map[string]string{"kiki_filter_name": "{{ 'kiki_lower' if inventory_hostname in ansible_play_hosts else 'kiki_upper' }}"}
		task["ansible.builtin.debug"] = map[string]string{"msg": "{{ ['MiXeD'] | map(kiki_filter_name) | first }}"}
		return []generatedFile{{Path: prefix + "filter_plugins/kiki_filters.py", Content: "class FilterModule:\n    def filters(self):\n        return {'kiki_lower': str.lower, 'kiki_upper': str.upper}\n"}}, nil
	}
	label := fmt.Sprint(task["name"])
	slug := strings.Fields(label)[1]
	task["ansible.builtin.include_tasks"] = map[string]string{"file": "{{ 'action_" + slug + "_member.yml' if inventory_hostname in ansible_play_hosts else 'action_" + slug + "_other.yml' }}"}
	task["vars"] = map[string]string{"kiki_dynamic_action_task": label + " · selected action"}
	files := []generatedFile{}
	for _, variant := range []string{"member", "other"} {
		name := "kiki_action_" + variant
		data, err := yaml.Marshal([]map[string]any{{"name": label + " · selected action", name: map[string]any{}}})
		if err != nil {
			return nil, err
		}
		files = append(files, generatedFile{Path: prefix + "tasks/action_" + slug + "_" + variant + ".yml", Content: string(data)}, generatedFile{Path: prefix + "action_plugins/" + name + ".py", Content: "from ansible.plugins.action import ActionBase\n\n\nclass ActionModule(ActionBase):\n    def run(self, tmp=None, task_vars=None):\n        result = super().run(tmp, task_vars)\n        result.update(changed=False, msg='action completed')\n        return result\n"})
	}
	return files, nil
}
