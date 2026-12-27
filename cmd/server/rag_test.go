package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeRoleBundleAndRAG(t *testing.T) {
	result, err := parseGeneration(`{"summary":"test","files":[{"path":"site.yml","content_lines":["---","- hosts: web","  roles:","    - demo"]},{"path":"roles/demo/tasks/main.yml","content_lines":["---","- ansible.builtin.debug:","    msg: test"]}]}`)
	if err != nil || len(result.Files) != 2 || !strings.Contains(result.YAML, "hosts: web") || !strings.Contains(result.Files[1].Content, "msg: test") {
		t.Fatalf("bundle: %+v %v", result, err)
	}
	dir := t.TempDir()
	t.Setenv("RAG_BACKEND", "json")
	if err = os.WriteFile(filepath.Join(dir, "test.log"), []byte("ERROR denied token=private-test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	chunks := (&accounts{}).retrieveRAGChunks(context.Background(), "test", dir, "denied", 3)
	if len(chunks) != 1 || chunks[0].Filename != "test.log" || chunks[0].Score <= 0 || strings.Contains(chunks[0].Text, "private-test") {
		t.Fatal(chunks)
	}
}
