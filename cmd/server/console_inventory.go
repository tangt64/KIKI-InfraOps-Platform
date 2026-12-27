package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type consoleServer struct {
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Group     string `json:"group_name"`
	Inventory string `json:"inventory"`
}

func (a *accounts) registeredServers(ctx context.Context) ([]consoleServer, error) {
	rows, err := a.db.QueryContext(ctx, "SELECT name,host,port,COALESCE(username,''),group_name,inventory FROM managed_servers ORDER BY inventory,group_name,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []consoleServer{}
	for rows.Next() {
		var item consoleServer
		if err = rows.Scan(&item.Name, &item.Host, &item.Port, &item.Username, &item.Group, &item.Inventory); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func generatedInventoryPath(inventory, group string) (string, error) {
	if !inventoryName.MatchString(inventory) || !inventoryName.MatchString(group) || inventory == "." || inventory == ".." || group == "." || group == ".." {
		return "", errors.New("Invalid inventory name")
	}
	root, err := filepath.Abs(managedRoot())
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "inventories", inventory+"-"+group+".yml"), nil
}

func generateInventoryContent(servers []consoleServer, group string) ([]byte, error) {
	groups := map[string]any{}
	for _, server := range servers {
		fields := map[string]any{"ansible_host": server.Host, "ansible_port": server.Port}
		if server.Username != "" {
			fields["ansible_user"] = server.Username
		}
		for _, name := range []string{group, server.Group} {
			child, err := ensureMapping(groups, name)
			if err != nil {
				return nil, err
			}
			hosts, err := ensureMapping(child, "hosts")
			if err != nil {
				return nil, err
			}
			hosts[server.Name] = fields
		}
	}
	return yaml.Marshal(map[string]any{"all": map[string]any{"children": groups}})
}

func (a *accounts) serveConsoleInventory(w http.ResponseWriter, r *http.Request) bool {
	browser := strings.HasPrefix(r.URL.Path, "/console/api/")
	cli := strings.HasPrefix(r.URL.Path, "/api/v1/")
	if !browser && !cli {
		return false
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/console/api/"), "/api/v1/")
	generated := path == "inventories/generated"
	lists := r.Method == "GET" && (generated || path == "logops/inventories")
	sync := r.Method == "POST" && path == "logops/servers/sync"
	analyze := r.Method == "POST" && path == "logops/servers/analyze"
	create := r.Method == "POST" && generated
	if !lists && !sync && !analyze && !create {
		return false
	}
	if _, ok := a.authorize(w, r, sync || analyze); !ok {
		return true
	}
	if lists && path == "logops/inventories" {
		item := map[string]any{"inventories": inventoryNames(), "default_inventory": setting("DEFAULT_INVENTORY", "lab")}
		if browser {
			writeJSON(w, 200, map[string]any{"ok": true, "inventories": item})
		} else {
			writeJSON(w, 200, item)
		}
		return true
	}
	servers, err := a.registeredServers(r.Context())
	if err != nil {
		authError(w, 503, "Server registry unavailable")
		return true
	}
	if lists {
		groups := map[string]int{}
		for _, server := range servers {
			groups[server.Inventory+"/kiki_registered"]++
			if server.Group != "kiki_registered" {
				groups[server.Inventory+"/"+server.Group]++
			}
		}
		names := []string{}
		for name := range groups {
			names = append(names, name)
		}
		sort.Strings(names)
		items := []map[string]any{}
		for _, name := range names {
			inventory, group, _ := strings.Cut(name, "/")
			path, err := generatedInventoryPath(inventory, group)
			if err != nil {
				continue
			}
			_, err = os.Stat(path)
			items = append(items, map[string]any{"name": name, "inventory": inventory, "group_name": group, "server_count": groups[name], "path": path, "exists": err == nil})
		}
		result := map[string]any{"items": items}
		if browser {
			writeJSON(w, 200, map[string]any{"ok": true, "inventories": result})
		} else {
			writeJSON(w, 200, result)
		}
		return true
	}
	var input struct {
		Inventory   string   `json:"inventory"`
		Group       string   `json:"group_name"`
		Names       []string `json:"server_names"`
		Title       string   `json:"title"`
		Prompt      string   `json:"prompt"`
		Constraints []string `json:"constraints"`
		Sync        bool     `json:"sync_inventory"`
	}
	input.Inventory = "lab"
	input.Group = "kiki_registered"
	input.Sync = true
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if browser {
		if err := r.ParseMultipartForm(2 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			authError(w, 400, "Invalid inventory request")
			return true
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if value := r.FormValue("inventory"); value != "" {
			input.Inventory = value
		}
		if value := r.FormValue("group_name"); value != "" {
			input.Group = value
		}
		input.Title = r.FormValue("title")
		input.Prompt = r.FormValue("prompt")
		input.Names = strings.Split(strings.ReplaceAll(r.FormValue("server_names"), ",", "\n"), "\n")
		input.Constraints = strings.Split(r.FormValue("constraints"), "\n")
		value := strings.ToLower(r.FormValue("sync_inventory"))
		input.Sync = value == "true" || value == "on" || value == "1" || value == "yes"
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		authError(w, 422, "Invalid inventory request")
		return true
	}
	names := map[string]bool{}
	for _, name := range input.Names {
		if name = strings.TrimSpace(name); name != "" {
			names[name] = true
		}
	}
	selected := []consoleServer{}
	for _, server := range servers {
		if server.Inventory == input.Inventory && (len(names) == 0 || names[server.Name]) && (!create || input.Group == "kiki_registered" || input.Group == server.Group) {
			selected = append(selected, server)
		}
	}
	if len(selected) == 0 {
		authError(w, 404, "registered servers not found")
		return true
	}
	filename, err := generatedInventoryPath(input.Inventory, input.Group)
	if err != nil {
		authError(w, 400, "Invalid inventory name")
		return true
	}
	content, err := generateInventoryContent(selected, input.Group)
	if err != nil || writeInventory(filename, content) != nil {
		authError(w, 500, "Inventory generation failed")
		return true
	}
	generatedResult := map[string]any{"inventory": input.Inventory, "group_name": input.Group, "server_count": len(selected), "path": filename, "content": string(content), "exists": true}
	result := generatedResult
	if sync || analyze {
		syncResult := map[string]any{"skipped": true}
		if sync || input.Sync {
			allowed := false
			for _, name := range inventoryNames() {
				if name == input.Inventory {
					allowed = true
				}
			}
			if !allowed {
				authError(w, 400, "Inventory not allowed")
				return true
			}
			inventoryLock.Lock()
			path, err := inventoryPath(input.Inventory)
			if err == nil {
				err = writeInventory(path, content)
			}
			inventoryLock.Unlock()
			if err != nil {
				authError(w, 500, "Inventory synchronization failed")
				return true
			}
			syncResult = map[string]any{"name": input.Inventory, "path": path, "content": string(content)}
		}
		result = map[string]any{"inventory": input.Inventory, "group_name": input.Group, "server_count": len(selected), "servers": selected, "inventory_content": string(content), "generated_inventory": generatedResult, "sync_result": syncResult}
		if analyze {
			if input.Title == "" {
				input.Title = "등록 서버 상태 분석"
			}
			if input.Prompt == "" {
				input.Prompt = "등록 서버 상태 및 로그 위험도를 읽기 전용으로 분석합니다."
			}
			details, _ := json.Marshal(selected)
			payload := generationInput{Title: input.Title, Inventory: input.Inventory, Group: input.Group, Prompt: input.Prompt + "\n등록 서버 목록: " + string(details), Constraints: append([]string{"읽기 중심 상태 점검", "실제 변경은 별도 승인 필요"}, input.Constraints...), Mode: "auto"}
			data, _ := json.Marshal(payload)
			req := r.Clone(r.Context())
			req.URL.Path = "/api/jobs"
			req.Method = "POST"
			req.Body = io.NopCloser(bytes.NewReader(data))
			req.Header.Set("Content-Type", "application/json")
			response := &nodePageResponse{header: make(http.Header), status: 200}
			if !a.serveGeneration(response, req) || response.status != 201 {
				authError(w, 502, "Job generation failed")
				return true
			}
			var job map[string]any
			if json.Unmarshal([]byte(response.body.String()), &job) != nil {
				authError(w, 502, "Invalid job response")
				return true
			}
			result["job"] = job
		}
	}
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, "result": result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}
