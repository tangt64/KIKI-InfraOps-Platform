package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

var catalogModuleName = regexp.MustCompile(`^[a-zA-Z0-9_]+\.[a-zA-Z0-9_]+\.[a-zA-Z0-9_]+$`)

var catalogBuilderModules = map[string]bool{
	"ansible.builtin.mount_facts":    true,
	"ansible.builtin.stat":           true,
	"ansible.builtin.find":           true,
	"community.general.systemd_info": true,
}

type moduleChoices []any

func (choices *moduleChoices) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '{' {
		return json.Unmarshal(data, (*[]any)(choices))
	}
	var descriptions map[string]json.RawMessage
	if err := json.Unmarshal(data, &descriptions); err != nil {
		return err
	}
	keys := make([]string, 0, len(descriptions))
	for key := range descriptions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	*choices = nil
	for _, key := range keys {
		*choices = append(*choices, key)
	}
	return nil
}

type ansibleOptionDoc struct {
	Description galaxyDescription           `json:"description"`
	Type        string                      `json:"type"`
	Elements    string                      `json:"elements"`
	Required    bool                        `json:"required"`
	Choices     moduleChoices               `json:"choices"`
	Suboptions  map[string]ansibleOptionDoc `json:"suboptions,omitempty"`
}

type ansibleModuleSchema struct {
	Summary     string                      `json:"short_description"`
	Description galaxyDescription           `json:"description"`
	Options     map[string]ansibleOptionDoc `json:"options"`
}

func literalOption(value any) bool {
	switch item := value.(type) {
	case string:
		return len(item) <= 500 && !strings.ContainsAny(item, "{}\r\n\x00")
	case []any:
		for _, child := range item {
			if !literalOption(child) {
				return false
			}
		}
	case map[string]any:
		for key, child := range item {
			if !literalOption(key) || !literalOption(child) {
				return false
			}
		}
	}
	return true
}

func documentedOptions(block builderBlock) (map[string]any, error) {
	options := map[string]any{}
	if block.Value != "" {
		switch block.Module {
		case "ansible.builtin.stat":
			options["path"] = block.Value
		case "community.general.systemd_info":
			options["unitname"] = []any{block.Value}
		}
	}
	for key, value := range block.Options {
		if key == "mount_binary" || options[key] != nil {
			return nil, &builderOptionError{block.Module, key, "unsupported or duplicate option"}
		}
		options[key] = value
	}
	for key, value := range options {
		items, list := value.([]any)
		if !list {
			items = []any{value}
		}
		for _, item := range items {
			if !literalOption(item) {
				return nil, &builderOptionError{block.Module, key, "literal values only"}
			}
			if key == "unitname" && block.Module == "community.general.systemd_info" {
				unit, _ := item.(string)
				if !builderSystemdUnit.MatchString(unit) {
					return nil, &builderOptionError{block.Module, key, "must be a full systemd unit name"}
				}
			}
		}
	}
	if block.Module == "ansible.builtin.stat" {
		block.Value, _ = options["path"].(string)
		if err := builderAbsolutePath(block, "path"); err != nil {
			return nil, err
		}
	}
	return options, nil
}

func readAnsibleModuleSchema(ctx context.Context, name string) (ansibleModuleSchema, error) {
	data, err := ansibleModuleDoc(ctx, name)
	var modules map[string]struct {
		Doc ansibleModuleSchema `json:"doc"`
	}
	if err != nil || json.Unmarshal(data, &modules) != nil || modules[name].Doc.Summary == "" {
		return ansibleModuleSchema{}, errors.New("module documentation unavailable")
	}
	return modules[name].Doc, nil
}

func ansibleModuleDoc(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return ansibleCommand(ctx, setting("ANSIBLE_DOC_BIN", "ansible-doc"), append([]string{"-t", "module", "-j"}, args...)...).Output()
}

func (a *accounts) serveBuilderCatalog(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/builder/modules" || r.Method != http.MethodGet {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		data, err := ansibleModuleDoc(r.Context(), "-l")
		var modules map[string]string
		if err != nil || json.Unmarshal(data, &modules) != nil {
			authError(w, 503, "러너에서 Ansible 모듈 목록을 읽을 수 없습니다.")
			return true
		}
		supported := make(map[string]bool, len(modules))
		for module := range modules {
			supported[module] = catalogModuleName.MatchString(module)
		}
		writeJSON(w, 200, map[string]any{"modules": modules, "builder_supported": supported})
		return true
	}
	if !catalogModuleName.MatchString(name) {
		authError(w, 400, "잘못된 모듈 이름입니다.")
		return true
	}
	doc, err := readAnsibleModuleSchema(r.Context(), name)
	if err != nil {
		authError(w, 404, "설치된 모듈 문서를 찾을 수 없습니다.")
		return true
	}
	writeJSON(w, 200, doc)
	return true
}
