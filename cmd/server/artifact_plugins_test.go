package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArtifactSequenceRecognizesCustomPlugins(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"site.yml":                    "- hosts: test\n  gather_facts: false\n  tasks:\n    - name: Probe\n      demo.team.probe:\n        text: \"{{ lookup('demo.team.marker') | normalize }}\"\n",
		"filter_plugins/normalize.py": "raise RuntimeError('static analysis must not import this')\n",
		"collections/ansible_collections/demo/team/plugins/lookup/marker.py": "# static fixture\n",
	}
	for path, content := range files {
		path = filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	steps := artifactSequence(dir, "site.yml")
	refs := map[string]string{}
	for _, step := range steps {
		refs[step["label"]] = step["source"]
	}
	if refs["normalize"] != "filter_plugins/normalize.py" || refs["demo.team.marker"] != "컬렉션 참조" {
		t.Fatalf("unexpected references: %v", steps)
	}
}
