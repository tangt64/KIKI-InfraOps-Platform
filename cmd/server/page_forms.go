package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func (a *accounts) servePageForms(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if a.roles == nil || r.Method != "POST" || path != "/prompt" && path != "/settings/llm" && path != "/settings/prompts" {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := r.ParseForm(); err != nil {
		authError(w, 400, "Invalid form")
		return true
	}
	req := r.Clone(r.Context())
	if req.Header.Get("X-CSRF-Token") == "" {
		req.Header.Set("X-CSRF-Token", r.FormValue("csrf_token"))
	}
	payload := map[string]any{}
	name := "settings"
	data := pageData{Active: name, Title: "설정", Class: "advanced-page", Inventories: inventoryNames(), CSRFToken: cookieValue(r, "kiki_csrf_token")}
	switch path {
	case "/prompt":
		name = "prompt"
		data.Active = name
		data.Title = "LLM 대화"
		data.Class = ""
		data.PromptText = r.FormValue("prompt")
		data.PromptSystem = r.FormValue("system_prompt")
		data.PromptTemperature = r.FormValue("temperature")
		if data.PromptTemperature == "" {
			data.PromptTemperature = "0.2"
		}
		temperature, err := strconv.ParseFloat(data.PromptTemperature, 64)
		if err != nil {
			authError(w, 422, "Invalid temperature")
			return true
		}
		payload = map[string]any{"prompt": data.PromptText, "system_prompt": data.PromptSystem, "temperature": temperature}
		req.URL.Path = "/api/prompt/run"
	case "/settings/llm":
		payload = map[string]any{"base_url": r.FormValue("base_url"), "model": r.FormValue("model"), "api_key": r.FormValue("api_key")}
		req.URL.Path = "/api/settings/llm"
		req.Method = "PUT"
	case "/settings/prompts":
		payload = map[string]any{"generation_system_prompt": r.FormValue("generation_system_prompt"), "remediation_system_prompt": r.FormValue("remediation_system_prompt")}
		req.URL.Path = "/api/settings/prompts"
		req.Method = "PUT"
	}
	body, _ := json.Marshal(payload)
	req.Body = io.NopCloser(bytes.NewReader(body))
	response := &nodePageResponse{header: make(http.Header), status: 200}
	if !a.servePrompt(response, req) && !a.serveSettings(response, req) {
		authError(w, 404, "Unsupported form")
		return true
	}
	if response.status >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.status)
		_, _ = w.Write([]byte(response.body.String()))
		return true
	}
	if name == "prompt" {
		var result map[string]any
		if json.Unmarshal([]byte(response.body.String()), &result) == nil {
			data.PromptResponse, _ = result["content"].(string)
		}
	} else {
		data.LLM = loadLLM()
		data.Prompts = getPrompts()
		data.FirstInventory = "prod"
		if len(data.Inventories) > 0 {
			data.FirstInventory = data.Inventories[0]
		}
		data.SettingsMessage = "System prompts saved."
		if strings.HasSuffix(path, "/llm") {
			data.SettingsMessage = "LLM settings saved."
		}
	}
	return renderNativePage(w, r, name, data)
}
