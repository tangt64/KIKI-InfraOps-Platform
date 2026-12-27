package main

import (
	"bytes"
	"encoding/json"
	"kiki-ops/internal/dispatch"
	"os"
	"strings"
	"testing"
)

func TestSessionLookupCannotLaunch(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIKI_REMOTE_STATE_DIR", root)
	t.Setenv("KIKI_REMOTE_INVENTORY", "lab")
	t.Setenv("KIKI_REMOTE_GROUP", "qa")
	s := dispatch.Session{ID: strings.Repeat("a", 64)}
	dir, err := sessionDir(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if follow(s, &out) == nil {
		t.Fatal("missing session")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal("lookup created session", err)
	}
	s.Start = &dispatch.Request{Inventory: "lab", Group: "qa"}
	if !os.IsExist(follow(s, &out)) {
		t.Fatal("duplicate start allowed")
	}
	s.Start = nil
	for file, value := range map[string]string{"output": "abcdef", "exit": "0"} {
		if err = os.WriteFile(dir+"/"+file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.Offset = 3
	if err = follow(s, &out); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	var a, b dispatch.Frame
	if dec.Decode(&a) != nil || dec.Decode(&b) != nil || string(a.Data) != "def" || a.Offset != 3 || b.Offset != 6 || b.Exit == nil || *b.Exit != 0 {
		t.Fatal(a, b)
	}
}

func TestRebootPreservesFinishedResult(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIKI_REMOTE_STATE_DIR", root)
	s := dispatch.Session{ID: strings.Repeat("b", 64)}
	dir, err := sessionDir(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"boot": "00000000-0000-0000-0000-000000000000", "output": "partial"} {
		if err = writeDurable(dir, name, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	for _, done := range []bool{false, true} {
		if done {
			if err = writeDurable(dir, "exit", []byte("2")); err != nil {
				t.Fatal(err)
			}
		}
		var buf bytes.Buffer
		if err = follow(s, &buf); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(&buf)
		var data, terminal dispatch.Frame
		if dec.Decode(&data) != nil || dec.Decode(&terminal) != nil || string(data.Data) != "partial" || terminal.Offset != 7 || terminal.Interrupted == done {
			t.Fatal(data, terminal)
		}
		if done && (terminal.Exit == nil || *terminal.Exit != 2) {
			t.Fatal("lost exit after reboot")
		}
		if !done && terminal.Exit != nil {
			t.Fatal("invented exit")
		}
	}
}
