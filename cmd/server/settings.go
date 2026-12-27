package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var settingsLock sync.Mutex

type promptSettings struct {
	Generation  string `json:"generation_system_prompt"`
	Remediation string `json:"remediation_system_prompt"`
}
type collectionSettings struct {
	Enabled   bool   `json:"enabled"`
	Targets   string `json:"targets"`
	Interval  int    `json:"interval_seconds"`
	Poll      int    `json:"queue_poll_seconds"`
	Retention int    `json:"retention_days"`
}

//go:embed generation_system_prompt.txt
var nativeGenerationPrompt string

//go:embed remediation_system_prompt.txt
var nativeRemediationPrompt string

func defaultPrompt(name string) string {
	if name == "DEFAULT_GENERATION_SYSTEM_PROMPT" {
		return strings.TrimSpace(nativeGenerationPrompt)
	}
	return strings.TrimSpace(nativeRemediationPrompt)
}

func loadRuntime() map[string]json.RawMessage {
	result := map[string]json.RawMessage{}
	if data, err := os.ReadFile(filepath.Join(setting("DATA_DIR", "data"), "runtime_settings.json")); err == nil {
		_ = json.Unmarshal(data, &result)
	}
	if result == nil {
		result = map[string]json.RawMessage{}
	}
	return result
}

func getPrompts() promptSettings {
	defaults := promptSettings{Generation: defaultPrompt("DEFAULT_GENERATION_SYSTEM_PROMPT"), Remediation: defaultPrompt("DEFAULT_REMEDIATION_SYSTEM_PROMPT")}
	var stored promptSettings
	if json.Unmarshal(loadRuntime()["prompts"], &stored) == nil {
		if strings.TrimSpace(stored.Generation) != "" {
			defaults.Generation = strings.TrimSpace(stored.Generation)
		}
		if strings.TrimSpace(stored.Remediation) != "" {
			defaults.Remediation = strings.TrimSpace(stored.Remediation)
		}
	}
	return defaults
}

func integerSetting(key string, fallback int) int {
	value, err := strconv.Atoi(setting(key, strconv.Itoa(fallback)))
	if err != nil {
		return fallback
	}
	return value
}

func getCollection() collectionSettings {
	result := collectionSettings{Enabled: true, Targets: setting("COLLECTION_TARGETS", "prod:all"), Interval: integerSetting("COLLECTION_INTERVAL_SECONDS", 300), Poll: integerSetting("COLLECTION_QUEUE_POLL_SECONDS", 5), Retention: integerSetting("COLLECTION_RETENTION_DAYS", 30)}
	_ = json.Unmarshal(loadRuntime()["collection"], &result)
	result.Interval = max(60, result.Interval)
	result.Poll = max(1, result.Poll)
	result.Retention = max(1, result.Retention)
	return result
}

func saveRuntime(key string, value any) error {
	values := loadRuntime()
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	values[key] = encoded
	encoded, err = json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	dir := setting("DATA_DIR", "data")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".runtime-settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(encoded); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, "runtime_settings.json"))
}

func (a *accounts) serveSettings(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimPrefix(r.URL.Path, "/api/settings/")
	if r.URL.Path != "/api/settings/"+path || path != "llm" && path != "prompts" && path != "collection" || r.Method != "GET" && r.Method != "PUT" {
		return false
	}
	if _, ok := a.authorize(w, r, path == "collection" || r.Method == "PUT"); !ok {
		return true
	}
	settingsLock.Lock()
	defer settingsLock.Unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	var err error
	switch path {
	case "llm":
		value := loadLLM()
		if r.Method == "PUT" {
			var next llmConfig
			if json.NewDecoder(r.Body).Decode(&next) != nil || strings.TrimSpace(next.BaseURL) == "" || strings.TrimSpace(next.Model) == "" || len(next.BaseURL) > 512 || len(next.APIKey) > 512 || len(next.Model) > 255 {
				authError(w, 422, "Invalid LLM settings")
				return true
			}
			next.BaseURL = strings.TrimRight(strings.TrimSpace(next.BaseURL), "/")
			if !strings.HasSuffix(next.BaseURL, "/v1") {
				next.BaseURL += "/v1"
			}
			next.Model = strings.TrimSpace(next.Model)
			next.APIKey = strings.TrimSpace(next.APIKey)
			if next.APIKey == "" {
				next.APIKey = value.APIKey
			}
			err = saveRuntime(path, next)
			value = next
		}
		if err == nil {
			writeJSON(w, 200, map[string]any{"base_url": value.BaseURL, "model": value.Model, "api_key": "", "api_key_configured": value.APIKey != ""})
			return true
		}
	case "prompts":
		value := getPrompts()
		if r.Method == "PUT" {
			var next promptSettings
			if json.NewDecoder(r.Body).Decode(&next) != nil {
				authError(w, 422, "Invalid prompt settings")
				return true
			}
			next.Generation = strings.TrimSpace(next.Generation)
			next.Remediation = strings.TrimSpace(next.Remediation)
			if next.Generation == "" {
				next.Generation = defaultPrompt("DEFAULT_GENERATION_SYSTEM_PROMPT")
			}
			if next.Remediation == "" {
				next.Remediation = defaultPrompt("DEFAULT_REMEDIATION_SYSTEM_PROMPT")
			}
			err = saveRuntime(path, next)
			value = next
		}
		if err == nil {
			writeJSON(w, 200, value)
			return true
		}
	case "collection":
		value := getCollection()
		if r.Method == "PUT" {
			next := collectionSettings{Enabled: true}
			if json.NewDecoder(r.Body).Decode(&next) != nil || strings.TrimSpace(next.Targets) == "" || len(next.Targets) > 1000 || next.Interval < 60 || next.Interval > 86400 || next.Poll < 1 || next.Poll > 300 || next.Retention < 1 || next.Retention > 3650 {
				authError(w, 422, "Invalid collection settings")
				return true
			}
			next.Targets = strings.TrimSpace(next.Targets)
			err = saveRuntime(path, next)
			value = next
		}
		if err == nil {
			writeJSON(w, 200, value)
			return true
		}
	default:
		err = errors.New("Invalid settings")
	}
	authError(w, 500, "Settings persistence failed")
	return true
}
