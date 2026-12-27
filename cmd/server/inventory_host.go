package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type inventoryHost struct {
	Hostname       string `json:"hostname"`
	Group          string `json:"group"`
	Host           string `json:"ansible_host"`
	Port           int    `json:"ansible_port"`
	User           string `json:"ansible_user"`
	Monitoring     bool   `json:"monitoring_enabled"`
	ExporterTarget string `json:"node_exporter_target"`
	ExporterPort   int    `json:"node_exporter_port"`
}

func ensureMapping(parent map[string]any, key string) (map[string]any, error) {
	current, exists := parent[key]
	if !exists || current == nil {
		child := map[string]any{}
		parent[key] = child
		return child, nil
	}
	child, ok := current.(map[string]any)
	if !ok {
		return nil, errors.New("existing inventory value must be a mapping")
	}
	return child, nil
}

func updateHost(document map[string]any, input inventoryHost) error {
	group, err := ensureMapping(document, "all")
	if err != nil {
		return err
	}
	if input.Group != "all" {
		children, err := ensureMapping(group, "children")
		if err != nil {
			return err
		}
		group, err = ensureMapping(children, input.Group)
		if err != nil {
			return err
		}
	}
	hosts, err := ensureMapping(group, "hosts")
	if err != nil {
		return err
	}
	host, err := ensureMapping(hosts, input.Hostname)
	if err != nil {
		return err
	}
	host["ansible_host"] = input.Host
	host["ansible_port"] = input.Port
	host["monitoring_enabled"] = input.Monitoring
	host["node_exporter_port"] = input.ExporterPort
	for key, value := range map[string]string{"ansible_user": input.User, "node_exporter_target": input.ExporterTarget} {
		if value == "" {
			delete(host, key)
		} else {
			host[key] = value
		}
	}
	return nil
}

func editInventoryHost(w http.ResponseWriter, r *http.Request, path, name string) {
	input := inventoryHost{Group: "all", Port: 22, Monitoring: true, ExporterPort: 9100}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if json.NewDecoder(r.Body).Decode(&input) != nil ||
		!inventoryName.MatchString(input.Hostname) || !inventoryName.MatchString(input.Group) ||
		len(input.Hostname) > 128 || len(input.Group) > 128 || input.Host == "" || utf8.RuneCountInString(input.Host) > 255 ||
		utf8.RuneCountInString(input.User) > 128 || utf8.RuneCountInString(input.ExporterTarget) > 255 ||
		input.Port < 1 || input.Port > 65535 || input.ExporterPort < 1 || input.ExporterPort > 65535 {
		authError(w, 422, "Invalid host registration")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		authError(w, 500, "Inventory read failed")
		return
	}
	document := map[string]any{}
	if err == nil && yaml.Unmarshal(data, &document) != nil {
		authError(w, 400, "Invalid inventory YAML")
		return
	}
	if document == nil {
		document = map[string]any{}
	}
	if err = updateHost(document, input); err != nil {
		authError(w, 400, err.Error())
		return
	}
	content, err := yaml.Marshal(document)
	if err != nil || writeInventory(path, content) != nil {
		authError(w, 500, "Inventory write failed")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "inventory": name, "hostname": input.Hostname, "group": input.Group})
}
