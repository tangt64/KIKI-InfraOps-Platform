package main

import (
	"strings"
	"testing"
)

func TestHTTPHealth(t *testing.T) {
	if s:=probeSummary([]incidentEvent{{Attributes:map[string]any{"file":"run.log"},Message:`"msg": "HTTP health failed port=8080 status=503"`}});!strings.Contains(s,"HTTP 503"){t.Fatal(s)}
	in := builderInput{Title: "qa", Group: "qa", Blocks: []builderBlock{{Module: "http_health"}}}
	for _, port := range []string{"0", "65536", "8080/other", "080", "-1", "127.0.0.1:80"} {
		in.Blocks[0].Value = port
		if _, err := builderYAML(in); err == nil {
			t.Fatal(port)
		}
	}
	in.Blocks[0].Value = "8080"
	for _, role := range []string{"", "health"} {
		in.Blocks[0].Role = role
		result, err := builderYAML(in)
		if err != nil {
			t.Fatal(err)
		}
		data := result.YAML
		for _, f := range result.Files {
			data += "\n" + f.Content
		}
		for _, s := range []string{"http://127.0.0.1:8080/health", "follow_redirects: none", "no_log: true", "use_proxy: false", "use_netrc: false", "ansible.builtin.assert", "not ansible_check_mode"} {
			if !strings.Contains(data, s) {
				t.Fatal(s, data)
			}
		}
	}
	if !incidentSignals["http_health"].MatchString(`"msg": "HTTP health failed port=8080 status=503"`) || incidentSignals["http_health"].MatchString(`"msg": "HTTP health passed port=8080 status=200"`) || incidentSignals["http_health"].MatchString("[ERROR]: Task failed: HTTP health failed port=8080 status=503") {
		t.Fatal("incorrect probe classification")
	}
}
