package main

import (
	"html/template"
	"os"
	"regexp"
	"strings"
)

// The SVG paths are trusted static application assets shared with the existing UI.
func pageIcon(name string) template.HTML {
	source, err := os.ReadFile("app/templates/agent_icons.html")
	if err != nil {
		return ""
	}
	pattern := regexp.MustCompile(`{% (?:if|elif) name == '([a-z]+)' %}([^\r\n]*)`)
	for _, match := range pattern.FindAllStringSubmatch(string(source), -1) {
		if match[1] == name {
			return template.HTML(`<svg class="agent-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" aria-hidden="true">` + strings.TrimSpace(match[2]) + "</svg>")
		}
	}
	return template.HTML(`<svg class="agent-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" aria-hidden="true"><path d="M4 4h16v13H9l-5 4zM8 8h8M8 12h5"/></svg>`)
}
