package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestNativePagesRender(t *testing.T) {
	t.Chdir("../..")
	for _, item := range []struct{ name, marker, active string }{
		{"login", "platform-login-form", "login"},
		{"index", "job-form", "main"},
		{"jobs", "job-template-section", "jobs"},
		{"job_detail", "save-job-template", "jobs"},
		{"dashboard", "작업 생성 추이", "dashboard"},
		{"monitoring", "monitor-app", "monitoring"},
		{"terminal", "terminal-command-form", "terminal"},
		{"prompt", "raw-prompt-form", "prompt"},
		{"rag", "rag-page", "rag"},
		{"job_logs", "log-collect-analyze-form", "jobs"},
		{"nodes", "node-ssh-form", "nodes"},
		{"node_detail", "Grafana", "nodes"},
		{"settings", "llm-settings-form", "settings"},
		{"agents", "agent-form", "agents"},
		{"console", "tab-dashboard", "console"},
	} {
		t.Run(item.name, func(t *testing.T) {
			tmpl, err := nativePageTemplate(item.name)
			if err != nil {
				t.Fatal(err)
			}
			data := pageData{Active: item.active, Inventories: []string{"lab"}, DefaultInventory: "lab", Job: jobRecord{ID: "test", Title: "<script>invalid</script>"}, CanManage: true, CanRun: true, Dashboard: dashboardData{Days: 7, Servers: 1, Healthy: 1, Total: 1, Series: []chartDay{{Date: "01/01", Total: 1}}, Recent: []jobRecord{{ID: "test"}}}}
			var out bytes.Buffer
			if err := tmpl.Execute(&out, data); err != nil {
				t.Fatal(err)
			}
			html := out.String()
			if !strings.Contains(html, item.marker) || strings.Contains(html, "{%") || strings.Contains(html, "<script>invalid</script>") {
				t.Fatal("Page rendering incompatible")
			}
		})
	}
}
