package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestInstalledRunnerForms(t *testing.T) {
	path := os.Getenv("KIKI_TEST_MODULE_DOCS")
	if path == "" {
		t.Skip("requires ansible-doc JSON export")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var docs map[string]struct{ Doc ansibleModuleSchema }
	if err := json.Unmarshal(data, &docs); err != nil {
		t.Fatal(err)
	}
	for name, entry := range docs {
		if !catalogModuleName.MatchString(name) || entry.Doc.Summary == "" {
			t.Errorf("missing schema for %s", name)
		}
		if _, err := json.Marshal(runnerJSONType(ansibleOptionDoc{Type: "dict", Suboptions: entry.Doc.Options})); err != nil {
			t.Errorf("model schema %s: %v", name, err)
		}
	}
	t.Logf("checked %d module documents", len(docs))
}
