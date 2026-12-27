package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestFindPairClarifiesBothPathsThenOnlyUnansweredTask(t *testing.T) {
	file := "지정할 디렉터리 두 곳의 바로 아래 일반 파일만 목록으로 조회해 주세요."
	link := "지정할 디렉터리 바로 아래의 심볼릭 링크만 목록으로 조회하고 대상을 따라가지 마세요."
	fileAnswered := strings.Replace(file, "지정할 디렉터리", "/etc와 /var/log", 1)
	linkAnswered := strings.Replace(link, "지정할 디렉터리", "/usr/bin", 1)
	for _, tc := range []struct {
		request       string
		first, second bool
	}{
		{file + " 이어서 " + link, true, true},
		{fileAnswered + " 이어서 " + link, false, true},
		{file + " 이어서 " + linkAnswered, true, false},
	} {
		w := httptest.NewRecorder()
		serveBuilderPlan(w, httptest.NewRequest(http.MethodPost, "/", nil), builderInput{
			Title: "경로 확인", Group: "kiki_go_test", Request: tc.request,
		})
		body := w.Body.String()
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `"needs_input":"paths"`) ||
			strings.Contains(body, "Task 1") != tc.first || strings.Contains(body, "Task 2") != tc.second {
			t.Fatalf("unexpected clarification for %q: %d %s", tc.request, w.Code, body)
		}
	}
	complete := fileAnswered + " 이어서 " + linkAnswered
	if clarifyFindPair(complete) != "" || len(explicitFindPair(complete)) != 2 {
		t.Fatalf("complete answer did not resolve both tasks: %s", complete)
	}
}

func TestFindPairAcceptsTaskTwoAnswerFirst(t *testing.T) {
	original := "지정할 디렉터리 두 곳의 바로 아래 일반 파일만 목록으로 조회해 주세요. 이어서 지정할 디렉터리 바로 아래 심볼릭 링크만 조회하고 따라가지 마세요."
	partial, err := applyFindPathAnswer(original, "Task 2는 /usr/bin")
	if err != nil || strings.Contains(clarifyFindPair(partial), "Task 2") || !strings.Contains(clarifyFindPair(partial), "Task 1") {
		t.Fatalf("unexpected clarification: %q, %v", clarifyFindPair(partial), err)
	}
	if _, err := applyFindPathAnswer(partial, "Task 2는 /etc"); err == nil {
		t.Fatal("accepted a replacement for the already answered task")
	}
	resolved, err := applyFindPathAnswer(partial, "Task 1은 /etc와 /var/log")
	pair := explicitFindPair(resolved)
	if err != nil || len(pair) != 2 ||
		!reflect.DeepEqual(pair[0].Options["paths"], []any{"/etc", "/var/log"}) ||
		!reflect.DeepEqual(pair[1].Options["paths"], []any{"/usr/bin"}) || pair[1].Options["follow"] != false {
		t.Fatalf("unexpected find tasks: %v, %v", pair, err)
	}
}

func TestFindPairAcceptsCombinedAnswers(t *testing.T) {
	request := "지정할 디렉터리 두 곳의 바로 아래 일반 파일만 목록으로 조회해 주세요. 이어서 지정할 디렉터리 바로 아래 심볼릭 링크만 조회하고 따라가지 마세요."
	for _, answer := range []string{
		"2번은 /usr/bin, 1번은 /etc와 /var/log",
		"1번은 /etc, /var/log, 2번은 /usr/bin",
	} {
		resolved, err := applyFindPathAnswers(request, answer)
		pair := explicitFindPair(resolved)
		if err != nil || clarifyFindPair(resolved) != "" || len(pair) != 2 ||
			!reflect.DeepEqual(pair[0].Options["paths"], []any{"/etc", "/var/log"}) ||
			!reflect.DeepEqual(pair[1].Options["paths"], []any{"/usr/bin"}) {
			t.Fatalf("combined answer %q: %v, %v", answer, pair, err)
		}
	}
	if resolved, err := applyFindPathAnswers(request, "2번은 /usr/bin, 1번은 상대경로"); err == nil || resolved != "" {
		t.Fatalf("invalid combined answer was applied: %q, %v", resolved, err)
	}
}

func TestFindPairClarifiesOnlyMissingTaskPath(t *testing.T) {
	file := "/etc와 /var/log 두 곳의 일반 파일을 바로 아래에서만 조회해 주세요."
	link := "바로 아래의 심볼릭 링크만 목록으로 조회하고 대상을 따라가지 마세요."
	request := file + " 이어서 " + link
	if question := clarifyFindPair(request); !strings.Contains(question, "Task 2 (심볼릭 링크 조회)") {
		t.Fatalf("wrong clarification: %q", question)
	}
	answered := file + " 이어서 /usr/bin " + link
	want, err := explicitFindBlock(file)
	pair := explicitFindPair(answered)
	if err != nil || clarifyFindPair(answered) != "" || len(pair) != 2 ||
		!reflect.DeepEqual(pair[0], want) || !reflect.DeepEqual(pair[1].Options["paths"], []any{"/usr/bin"}) {
		t.Fatalf("unexpected plan after clarification: %v, %v", pair, err)
	}
	missingFile := "/etc와 다른 디렉터리 두 곳의 바로 아래 일반 파일만 조회해 주세요."
	if question := clarifyFindPair("/usr/bin " + link + " 이어서 " + missingFile); !strings.Contains(question, "Task 2 (일반 파일 조회)") || !strings.Contains(question, "1개") {
		t.Fatalf("wrong partial file clarification: %q", question)
	}
}

func TestFindPairKeepsTaskOptionsSeparate(t *testing.T) {
	request := "/etc와 /var/log 두 곳의 일반 파일을 바로 아래에서만 조회해 주세요. 이어서 /usr/bin 바로 아래의 심볼릭 링크만 목록으로 조회하고 대상을 따라가지 마세요."
	in := builderInput{Title: "두 조회", Group: "kiki_go_test", Request: request}
	const mixed = `{"blocks":[{"module":"ansible.builtin.find","options":{"paths":["/etc","/var/log","/usr/bin"],"file_type":"link","follow":false,"recurse":false}}]}`
	blocks, _, retries, err := generateBuilderPlan(in, builderPlanInstructions, nil, func(string) (string, error) { return mixed, nil })
	if err != nil || retries != 1 || len(blocks) != 2 {
		t.Fatalf("retries=%d blocks=%v err=%v", retries, blocks, err)
	}
	if checkFindPair(blocks, explicitFindPair(request)) != nil ||
		blocks[0].Options["file_type"] != "file" || blocks[1].Options["file_type"] != "link" || blocks[1].Options["follow"] != false {
		t.Fatalf("mixed options: %v", blocks)
	}
}

func TestFindPlanRequiresUserSpecifiedDirectory(t *testing.T) {
	for _, test := range []struct {
		request  string
		accepted bool
	}{
		{"설정 디렉터리에서 일반 파일을 찾아 주세요", false},
		{"https://example.com 문서를 참고해 파일을 찾아 주세요", false},
		{"/var에서 파일을 찾아 주세요", false},
		{"/etc에서 파일을 찾아 주세요", true},
	} {
		t.Run(test.request, func(t *testing.T) {
			in := builderInput{Title: "파일 조회", Group: "kiki_go_test", Request: test.request}
			_, result, _, err := generateBuilderPlan(in, builderPlanInstructions, nil, func(string) (string, error) {
				return `{"blocks":[{"module":"ansible.builtin.find","options":{"paths":["/etc"],"recurse":false}}]}`, nil
			})
			if test.accepted {
				if err != nil || result.YAML == "" {
					t.Fatalf("valid plan rejected: %v", err)
				}
			} else if !errors.Is(err, errFindPathClarification) || result.YAML != "" {
				t.Fatalf("expected clarification without draft, got %v, %q", err, result.YAML)
			}
		})
	}
}

func TestFindPlanPreservesOptionsWhenModelRepeatsShortName(t *testing.T) {
	in := builderInput{Title: "디렉터리 조회", Group: "kiki_go_test", Request: "/etc에서 디렉터리 조회"}
	const response = `{"blocks":[{"module":"find","options":{"paths":["/etc"],"file_type":"directory","recurse":false}}]}`
	blocks, result, retries, err := generateBuilderPlan(in, builderPlanInstructions, nil, func(string) (string, error) { return response, nil })
	if err != nil || retries != 1 || len(blocks) != 1 || blocks[0].Module != "ansible.builtin.find" || !strings.Contains(result.YAML, "file_type: directory") {
		t.Fatalf("retries=%d error=%v YAML=%q", retries, err, result.YAML)
	}
}

func TestGenerateBuilderPlanRepairsRepeatedDocumentedOptions(t *testing.T) {
	const wrong = `{"blocks":[{"module":"ansible.builtin.find","options":{"file_type":"regular","recurse":"false"}}]}`
	input := builderInput{Title: "파일 조회", Inventory: "lab", Group: "kiki_go_test", Request: "/etc에서 파일 조회", schema: func(string) (ansibleModuleSchema, error) {
		return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
			"paths":     {Type: "list", Elements: "path", Required: true},
			"recurse":   {Type: "bool"},
			"file_type": {Type: "str", Choices: []any{"any", "directory", "file", "link"}, Description: galaxyDescription{"Type of file to select."}},
		}}, nil
	}}
	for _, test := range []struct {
		name, repair string
		success      bool
	}{
		{"corrected", `{"patches":{"0":{"file_type":"file","paths":["/etc"],"recurse":false}}}`, true},
		{"rejected", `{"patches":{"0":{"file_type":"regular","paths":["/etc"],"recurse":false}}}`, false},
		{"incomplete", `{"patches":{"0":{"file_type":"file","recurse":false}}}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			_, result, retries, err := generateBuilderPlan(input, builderPlanInstructions, nil, func(prompt string) (string, error) {
				calls++
				if calls == 2 {
					for _, field := range []string{"paths: required", "recurse: must have type bool", "file_type: must be one of"} {
						if !strings.Contains(prompt, field) {
							t.Fatalf("missing first-pass diagnostic %q", field)
						}
					}
				}
				if calls < 3 {
					return wrong, nil
				}
				for _, expected := range []string{`"type":"str"`, `"choices":["any","directory","file","link"]`, `"type":"bool"`, `"elements":"path","required":true`} {
					if !strings.Contains(prompt, expected) {
						t.Fatalf("missing runner document field %q", expected)
					}
				}
				return test.repair, nil
			})
			if calls != 3 || retries != 2 || (err == nil) != test.success {
				t.Fatalf("calls=%d retries=%d err=%v", calls, retries, err)
			}
			if test.success && (!strings.Contains(result.YAML, "file_type: file") || !strings.Contains(result.YAML, "- /etc") || !strings.Contains(result.YAML, "recurse: false")) {
				t.Fatal(result.YAML)
			}
			if !test.success && result.YAML != "" {
				t.Fatal("invalid repair returned YAML")
			}
		})
	}
}

func TestGenerateBuilderPlanRetriesModuleUsedAsRole(t *testing.T) {
	const wrong = `{"blocks":[{"module":"ansible.builtin.mount_facts","role":"ansible.builtin.mount_facts","value":""},{"module":"community.general.systemd_info","role":"community.general.systemd_info","value":"systemd-journald.service"}]}`
	const corrected = `{"blocks":[{"module":"community.general.systemd_info","role":"","value":"systemd-journald.service"}]}`
	input := builderInput{Title: "systemd 조회", Inventory: "lab", Group: "kiki_go_test"}
	installed := map[string]string{"ansible.builtin.mount_facts": "", "community.general.systemd_info": ""}
	for _, test := range []struct {
		name    string
		retry   string
		success bool
	}{
		{"corrected", corrected, true},
		{"same mistake", wrong, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			blocks, result, regenerated, err := generateBuilderPlan(input, builderPlanInstructions, installed, func(prompt string) (string, error) {
				calls++
				if calls == 1 {
					return wrong, nil
				}
				if !strings.Contains(prompt, `"ansible.builtin.mount_facts" as a role`) {
					t.Fatalf("retry prompt lacks role error: %s", prompt)
				}
				return test.retry, nil
			})
			if calls != 2 || regenerated != 1 || (err == nil) != test.success {
				t.Fatalf("calls=%d regenerated=%d err=%v", calls, regenerated, err)
			}
			if !test.success {
				if result.YAML != "" || len(blocks) != 0 {
					t.Fatal("a rejected plan returned a draft")
				}
				return
			}
			if len(blocks) != 1 || !strings.Contains(result.YAML, "systemd-journald.service") || strings.Contains(result.YAML, "include_role") {
				t.Fatalf("unexpected regenerated draft: %s", result.YAML)
			}
		})
	}
}

func TestGenerateBuilderPlanRetriesDocumentedFindOptions(t *testing.T) {
	input := builderInput{Title: "파일 조회", Inventory: "lab", Group: "kiki_go_test", Request: "/etc에서 파일 조회",
		schema: func(string) (ansibleModuleSchema, error) {
			return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
				"paths":     {Type: "list", Elements: "path", Required: true},
				"file_type": {Type: "str", Choices: []any{"directory", "file"}},
				"recurse":   {Type: "bool"},
			}}, nil
		}}
	for _, test := range []struct{ name, options, correction string }{
		{"required", `{"file_type":"file"}`, "paths: required by runner documentation"},
		{"type", `{"paths":"/etc"}`, "paths: must have type list"},
		{"choice", `{"paths":["/etc"],"file_type":"regular"}`, `file_type: must be one of ["directory","file"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			_, result, regenerated, err := generateBuilderPlan(input, builderPlanInstructions, nil, func(prompt string) (string, error) {
				calls++
				if calls == 1 {
					return `{"blocks":[{"module":"ansible.builtin.find","options":` + test.options + `}]}`, nil
				}
				if !strings.Contains(prompt, test.correction) {
					t.Fatalf("expected %q in retry prompt", test.correction)
				}
				return `{"blocks":[{"module":"ansible.builtin.find","options":{"paths":["/etc"],"file_type":"file"}}]}`, nil
			})
			if err != nil || calls != 2 || regenerated != 1 || !strings.Contains(result.YAML, "file_type: file") {
				t.Fatalf("calls=%d regenerated=%d error=%v YAML=%q", calls, regenerated, err, result.YAML)
			}
		})
	}
}

func TestGenerateBuilderPlanRetriesInvalidStatPath(t *testing.T) {
	input := builderInput{Title: "stat 조회", Inventory: "lab", Group: "kiki_go_test"}
	const corrected = `{"blocks":[{"module":"ansible.builtin.stat","value":"/etc/hostname"}]}`
	for _, test := range []struct {
		name, bad, correction string
	}{
		{"missing", `{"module":"ansible.builtin.stat"}`, "stat.path: required"},
		{"relative", `{"module":"ansible.builtin.stat","value":"etc/hostname"}`, "stat.path: must be an absolute path"},
		{"wrong type", `{"module":"ansible.builtin.stat","value":42}`, "value must be a JSON string"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			_, result, regenerated, err := generateBuilderPlan(input, builderPlanInstructions, nil, func(prompt string) (string, error) {
				calls++
				if calls == 1 {
					return `{"blocks":[` + test.bad + `]}`, nil
				}
				if !strings.Contains(prompt, test.correction) {
					t.Fatalf("expected correction %q in %q", test.correction, prompt)
				}
				return corrected, nil
			})
			if err != nil || calls != 2 || regenerated != 1 || !strings.Contains(result.YAML, "path: /etc/hostname") {
				t.Fatalf("calls=%d regenerated=%d error=%v YAML=%q", calls, regenerated, err, result.YAML)
			}
		})
	}
}
