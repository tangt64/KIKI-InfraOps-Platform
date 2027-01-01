package main

import "testing"

func TestKoreanNestedRetry(t *testing.T) {
	in := builderInput{Title: "경로 확인", Group: "kiki_go_test", Request: "/var/log는 폴더, /etc/hosts는 일반 파일이 맞는지 확인해줘"}
	in.schema = func(string) (ansibleModuleSchema, error) {
		return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
			"paths": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{
				"path": {Type: "path", Required: true}, "name": {Type: "str", Required: true}, "kind": {Type: "str", Required: true},
			}},
		}}, nil
	}
	_, _, firstRetry, firstErr := generateBuilderPlan(in, "", map[string]string{pathInfoID: ""}, func(string) (string, error) { return "directory,file", nil })
	if firstErr != nil || firstRetry != 0 {
		t.Fatal(firstErr, firstRetry)
	}
	calls := 0
	blocks, _, retry, err := generateBuilderPlan(in, "", map[string]string{pathInfoID: ""}, func(string) (string, error) {
		calls++
		if calls == 1 {
			return `{"paths":[{"path":"/etc/hosts","kind":"file"},{"path":"/var/log","kind":"directory"}]}`, nil
		}
		return "directory,file", nil
	})
	if err != nil || retry != 1 || len(blocks) != 1 {
		t.Fatal(err, retry, blocks)
	}
	rows := blocks[0].Options["paths"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["name"] != "log" || rows[1].(map[string]any)["kind"] != "file" {
		t.Fatal(rows)
	}
	if _, err := requestedChecks("/etc와 /usr/bin은 폴더가 맞는지 확인"); err == nil {
		t.Fatal("missing first type accepted")
	}

	calls = 0
	blocks, _, retry, err = generateBuilderPlan(in, "", map[string]string{pathInfoID: ""}, func(string) (string, error) {
		calls++
		return "file,directory", nil
	})
	if err != nil || retry != 1 || calls != 2 ||
		blocks[0].Options["paths"].([]any)[0].(map[string]any)["kind"] != "directory" {
		t.Fatal("expected explicit user values after two mismatches", err)
	}
	for _, request := range []string{"/etc가 파일이 아닌지 확인", "/etc가 폴더 또는 파일인지 확인", "/root는 폴더인지 확인"} {
		if _, err := requestedChecks(request); err == nil {
			t.Fatal("accepted uncertain or out-of-scope input", request)
		}
	}
}

func TestPathCheckRejectsTruncatedAndNegatedRequests(t *testing.T) {
	requests := []string{
		"/etc/hosts+backup는 파일, /var/log는 폴더가 맞는지 확인해줘",
		"/etc/hosts.는 파일, /var/log는 폴더가 맞는지 확인해줘",
		"/etc/hosts백업은 파일, /var/log는 폴더가 맞는지 확인해줘",
		"/etc/hosts는 파일이면 안 됩니다. /var/log는 폴더가 맞는지 확인해줘",
		"/etc/hosts는 파일이 맞지 않은지, /var/log는 폴더인지 확인해줘",
	}
	for _, request := range requests {
		_, _, _, err := generateBuilderPlan(builderInput{Request: request}, "", map[string]string{pathInfoID: ""}, func(string) (string, error) {
			t.Fatal("ambiguous request reached the model", request)
			return "", nil
		})
		if err == nil {
			t.Fatal("accepted", request)
		}
	}
}
