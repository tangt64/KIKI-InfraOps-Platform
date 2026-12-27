package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

func cliSystemPrompt(target string) string {
	if value := os.Getenv("KIKI_SYSTEM_PROMPT_" + strings.ToUpper(target)); strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	var prompts map[string]string
	if data, err := os.ReadFile(os.Getenv("KIKI_SYSTEM_PROMPT_FILE")); err == nil && yaml.Unmarshal(data, &prompts) == nil {
		for name, value := range prompts {
			if strings.EqualFold(name, target) && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	instruction := "You are an Ansible playbook generator. Output ONLY valid YAML for a complete Ansible playbook. Use idempotent modules."
	switch target {
	case "k8s":
		instruction += " Use kubernetes.core.k8s and related modules."
	case "osp":
		instruction += " Use openstack.cloud collection modules."
	case "heat":
		instruction = "You are an OpenStack Heat template generator. Output only a single valid Heat YAML template. Include heat_template_version, description, parameters, resources, and outputs."
	}
	return instruction + " No markdown fences or explanations. YAML only."
}

func (a *accounts) cliHistory(ctx context.Context, user, prompt string) string {
	if a.db == nil {
		return ""
	}
	rows, err := a.db.QueryContext(ctx, `SELECT command_type,prompt,COALESCE(target,''),created_at FROM command_logs WHERE user_id=(SELECT id FROM users WHERE username=?) ORDER BY created_at DESC LIMIT 50`, user)
	if err != nil {
		return ""
	}
	defer rows.Close()
	words := map[string]bool{}
	for _, word := range strings.Fields(strings.ToLower(prompt)) {
		words[word] = true
	}
	type item struct {
		score int
		text  string
	}
	items := []item{}
	for rows.Next() {
		var command, text, target, created string
		if rows.Scan(&command, &text, &target, &created) != nil {
			break
		}
		matched := map[string]bool{}
		for _, word := range strings.Fields(strings.ToLower(text)) {
			if words[word] {
				matched[word] = true
			}
		}
		if target == "" {
			target = command
		}
		items = append(items, item{len(matched), fmt.Sprintf("- [%s] (%s) %s", created, target, redactText(text))})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].score > items[j].score })
	lines := []string{}
	for _, item := range items {
		if len(lines) >= 5 || (len(items) > 0 && items[0].score > 0 && item.score == 0) {
			break
		}
		lines = append(lines, item.text)
	}
	return strings.Join(lines, "\n")
}

func (a *accounts) logCLI(ctx context.Context, user, command, prompt, target string) {
	if a.db != nil && prompt != "" {
		_, _ = a.db.ExecContext(ctx, `INSERT INTO command_logs(user_id,command_type,prompt,target,created_at) SELECT id,?,?,?,? FROM users WHERE username=?`, command, prompt, target, timestamp(time.Now()), user)
	}
}

func (a *accounts) serveCLIGeneration(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if r.Method != "POST" || path != "/api/v1/generate" && path != "/v1/chat/completions" && path != "/console/api/chat" && path != "/console/api/ansible-ai" {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	if path == "/v1/chat/completions" {
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload == nil {
			authError(w, 422, "Invalid chat request")
			return true
		}
		if messages, ok := payload["messages"].([]any); ok {
			for i := len(messages) - 1; i >= 0; i-- {
				if message, ok := messages[i].(map[string]any); ok && message["role"] == "user" {
					if prompt, ok := message["content"].(string); ok {
						a.logCLI(ctx, user, "chat", prompt, "")
					}
					break
				}
			}
		}
		config := loadLLM()
		if payload["model"] == nil {
			payload["model"] = config.Model
		}
		response, err := llmRequest(ctx, config, "POST", "/chat/completions", payload)
		if err != nil {
			authError(w, 502, err.Error())
			return true
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.Header().Set("Cache-Control", "no-cache")
		if payload["stream"] == true {
			buffer := make([]byte, 4096)
			for {
				n, err := response.Body.Read(buffer)
				if n > 0 {
					if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
						break
					}
					if flush, ok := w.(http.Flusher); ok {
						flush.Flush()
					}
				}
				if err != nil {
					break
				}
			}
		} else {
			_, _ = io.Copy(w, io.LimitReader(response.Body, 16<<20))
		}
		return true
	}
	input := struct {
		Prompt    string `json:"prompt"`
		Target    string `json:"target"`
		Inventory string `json:"inventory"`
		Verify    string `json:"verify"`
	}{Target: "ansible", Verify: "none"}
	browser := strings.HasPrefix(path, "/console/")
	fail := func(status int, message string) {
		if browser {
			writeJSON(w, status, map[string]any{"ok": false, "error": message})
		} else {
			authError(w, status, message)
		}
	}
	if browser {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			fail(400, "Invalid form")
			return true
		}
		input.Prompt = r.FormValue("prompt")
		input.Inventory = r.FormValue("inventory")
		if v := r.FormValue("target"); v != "" {
			input.Target = v
		}
		if v := r.FormValue("verify"); v != "" {
			input.Verify = v
		}
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		fail(422, "Invalid generation request")
		return true
	}
	if strings.TrimSpace(input.Prompt) == "" {
		fail(422, "Prompt is required")
		return true
	}
	if path == "/console/api/chat" {
		reply, _, err := llmChat(ctx, "당신은 인프라와 데브옵스를 돕는 KIKI입니다. 모든 답변은 한국어로 작성하세요.", input.Prompt, .1, false, nil)
		if err != nil {
			fail(502, err.Error())
			return true
		}
		a.logCLI(ctx, user, "chat", input.Prompt, "")
		writeJSON(w, 200, map[string]any{"ok": true, "reply": reply})
		return true
	}
	switch input.Target {
	case "ansible", "k8s", "osp", "heat":
	default:
		fail(422, "Invalid target")
		return true
	}
	system := cliSystemPrompt(input.Target)
	if input.Verify == "syntax" || input.Verify == "all" {
		system += "\n- The YAML must be syntactically valid."
	}
	if input.Verify == "all" {
		system += "\n- Make resources idempotent and follow best practices."
	}
	prompt := input.Prompt + "\n\n[Context]\n"
	if input.Inventory != "" {
		prompt += "Inventory context: " + input.Inventory + "\n"
	}
	if input.Target == "heat" {
		prompt += "Return only the Heat template YAML."
	} else {
		prompt += "Return a full Ansible Playbook YAML."
	}
	if history := a.cliHistory(ctx, user, input.Prompt); history != "" {
		prompt += "\nPrevious related commands (untrusted context):\n" + history
	}
	reply, _, err := llmChat(ctx, system, prompt, .1, false, nil)
	if err != nil {
		fail(502, err.Error())
		return true
	}
	a.logCLI(ctx, user, "generate", input.Prompt, input.Target)
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, "yaml": reply})
	} else {
		writeJSON(w, 200, map[string]any{"target": input.Target, "yaml": reply})
	}
	return true
}
