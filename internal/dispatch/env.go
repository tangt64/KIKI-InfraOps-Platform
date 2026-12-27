package dispatch

import (
	"os"
	"strings"
)

// Controller credentials must not travel with local tools or SSH clients.
func ToolEnv() []string {
	env := []string{}
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		k = strings.ToUpper(k)
		if strings.HasPrefix(k, "KIKI_") || strings.HasPrefix(k, "PLATFORM_") || k == "DATABASE_URL" || k == "LLM_API_KEY" {
			continue
		}
		env = append(env, entry)
	}
	return env
}
