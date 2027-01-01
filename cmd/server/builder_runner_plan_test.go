package main

import (
	"strings"
	"testing"
)

func TestNarrowRunnerChoices(t *testing.T) {
	spec := map[string]ansibleOptionDoc{"manager": {Type: "list", Choices: moduleChoices{"apt", "auto", "rpm"}}}
	args := map[string]any{"manager": []any{"apt", "auto", "rpm"}}
	if err := narrowDocumentChoices(args, spec, "패키지 관리자를 자동으로 선택"); err != nil {
		t.Fatal(err)
	}
	values := args["manager"].([]any)
	if len(values) != 1 || values[0] != "auto" {
		t.Fatal(values)
	}
}

func TestRunnerRetryCorrectsSchemaValidPathInItsOwnTask(t *testing.T) {
	const id = "lab.check.entries_info"
	in := builderInput{Title: "조회", Group: "qa", Request: id + " 첫 작업은 /etc/hosts, 이어서 " + id + " 두 번째 작업은 /var/log",
		schema: func(string) (ansibleModuleSchema, error) {
			return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
				"entries": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{
					"path": {Type: "path", Required: true}, "enabled": {Type: "bool"},
				}},
			}}, nil
		}}
	if repeatedPathIntent(in.Request + " 유형이 맞는지 확인") {
		t.Fatal("explicit runner module was overridden by the path fixture")
	}
	format := runnerOutputSchema([]string{id, id}, in.schema)
	items := format["properties"].(map[string]any)["options"].(map[string]any)["items"].(map[string]any)
	if items["properties"].(map[string]any)["entries"].(map[string]any)["type"] != "array" {
		t.Fatal("repeated module lost its option schema", format)
	}
	calls := 0
	_, draft, retries, err := planRunnerModules(in, []string{id, id}, func(prompt string) (string, error) {
		calls++
		if calls == 1 {
			return `{"options":[{"entries":[{"path":"/tmp","enabled":true}]},{"entries":[{"path":"/var/log","enabled":"bad"}]}]}`, nil
		}
		if !strings.Contains(prompt, "Task 1: entries[0].path") || !strings.Contains(prompt, "Task 2: lab.check.entries_info.entries[0].enabled") ||
			!strings.Contains(prompt, "The path fields in order are [\"/etc/hosts\"].") {
			t.Fatal(prompt)
		}
		return `{"options":[{"entries":[{"path":"/etc/hosts","enabled":true}]},{"entries":[{"path":"/var/log","enabled":true}]}]}`, nil
	})
	first, second := strings.Index(draft.YAML, "/etc/hosts"), strings.Index(draft.YAML, "/var/log")
	if err != nil || retries != 1 || first < 0 || second < first || strings.Contains(draft.YAML, "/tmp") {
		t.Fatal(err, retries, draft.YAML)
	}
}

func TestRunnerRetryOnlyAcceptsExplicitMissingRequiredValue(t *testing.T) {
	const id = "lab.check.entries_info"
	for _, test := range []struct {
		request     string
		wantYAML    bool
		placeholder bool
	}{
		{"포트 443을 조회해줘", true, false},
		{"443번 포트를 조회해줘", true, false},
		{"포트를 조회해줘", false, false},
		{"443초 안에 포트를 조회해줘", false, false},
		{"포트 443 또는 80을 조회해줘", false, false},
		{"포트 번호를 아직 정하지 않았으니 먼저 물어봐줘", false, true},
	} {
		in := builderInput{Title: "조회", Group: "qa", Request: id + " " + test.request,
			schema: func(string) (ansibleModuleSchema, error) {
				return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
					"port": {Type: "int", Required: true},
				}}, nil
			}}
		calls := 0
		_, draft, retries, err := planRunnerModules(in, []string{id}, func(prompt string) (string, error) {
			calls++
			if calls == 1 {
				if test.placeholder {
					return `{"options":[{"port":0}]}`, nil
				}
				return `{"options":[{}]}`, nil
			}
			if !test.placeholder && !strings.Contains(prompt, "port: required by runner") {
				t.Fatal(prompt)
			}
			return `{"options":[{"port":443}]}`, nil
		})
		if calls != 2 || retries != 1 || (err == nil) != test.wantYAML {
			t.Fatal(test.request, calls, retries, err)
		}
		if test.wantYAML && !strings.Contains(draft.YAML, "port: 443") || !test.wantYAML && (draft.YAML != "" || !strings.Contains(err.Error(), "값을 요청에 명시")) {
			t.Fatal(test.request, draft.YAML, err)
		}
	}
}

func TestRunnerDocumentPlan(t *testing.T) {
	const id = "lab.check.entries_info"
	input := builderInput{Title: "테스트", Group: "test", Request: id + " 목록 조회", schema: func(string) (ansibleModuleSchema, error) {
		return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{"entries": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{"port": {Type: "int", Required: true}}}}}, nil
	}}
	run := func(output string) error {
		_, _, _, err := generateBuilderPlan(input, "", map[string]string{id: "query"}, func(string) (string, error) { return output, nil })
		return err
	}
	for _, bad := range []string{`{"options":[{"entries":[{"port":"80"}]}]}`, `{"options":[{"entries":[{}]}]}`, `{"options":[{"entries":[{"token":"x"}]}]}`, `{"module":"other","options":[{}]}`} {
		if run(bad) == nil {
			t.Fatal("accepted invalid response", bad)
		}
	}
	calls := 0
	blocks, draft, retries, err := generateBuilderPlan(input, "", map[string]string{id: "query"}, func(prompt string) (string, error) {
		calls++
		if calls == 1 {
			return `{"options":[{"entries":[{"port":false}]}]}`, nil
		}
		if !strings.Contains(prompt, "port") {
			t.Fatal(prompt)
		}
		return `{"options":[{"entries":[{"port":80},{"port":443}]}]}`, nil
	})
	if err != nil || len(blocks) != 1 || blocks[0].Module != id || retries != 1 || !strings.Contains(draft.YAML, "port: 443") {
		t.Fatal(err, draft.YAML)
	}
}

func TestKoreanNestedPathRetry(t *testing.T) {
	const id = "lab.check.paths_info"
	input := builderInput{Title: "조회", Group: "test", Request: id + " /etc/hosts 파일과 /etc 디렉터리를 차례로 확인해 줘", schema: func(string) (ansibleModuleSchema, error) {
		return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{"paths": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{"path": {Type: "path", Required: true}}}}}, nil
	}}
	for _, bad := range []string{`[{"path":"/etc"}]`, `[{"path":"/etc"},{"path":"/etc/hosts"}]`, `[{"path":"/etc/hosts"},{"path":"/tmp"}]`} {
		_, _, retry, err := planRunnerModules(input, []string{id}, func(prompt string) (string, error) {
			if strings.Contains(prompt, "Correct the following") {
				return `{"options":[{"paths":[{"path":"/etc/hosts"},{"path":"/etc"}]}]}`, nil
			}
			return `{"options":[{"paths":` + bad + `}]}`, nil
		})
		if err != nil || retry != 1 {
			t.Fatal(bad, retry, err)
		}
	}
}

func TestRunnerRetryReportsAllNestedErrorsAndPreservesValidTask(t *testing.T) {
	const id = "lab.check.entries_info"
	in := builderInput{Title: "조회", Group: "qa", Request: id + " 첫 번째 목록과 두 번째 목록을 각각 조회",
		schema: func(string) (ansibleModuleSchema, error) {
			return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
				"entries": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{
					"port": {Type: "int", Required: true}, "enabled": {Type: "bool", Required: true},
				}},
			}}, nil
		}}
	calls := 0
	blocks, _, retry, err := planRunnerModules(in, []string{id, id}, func(prompt string) (string, error) {
		calls++
		if calls == 1 {
			return `{"options":[{"entries":[{"port":80,"enabled":true}]},{"entries":[{"port":"443","enabled":"no"},{"port":22,"enabled":0}]}]}`, nil
		}
		for _, field := range []string{"Task 2:", "entries[0].port", "entries[0].enabled", "entries[1].enabled"} {
			if !strings.Contains(prompt, field) {
				t.Errorf("missing correction for %s", field)
			}
		}
		return `{"options":[{"entries":[{"port":999,"enabled":false}]},{"entries":[{"port":443,"enabled":false},{"port":22,"enabled":true}]}]}`, nil
	})
	if err != nil || retry != 1 || calls != 2 {
		t.Fatal(err, retry, calls)
	}
	if got := blocks[0].Options["entries"].([]any)[0].(map[string]any)["port"]; got != float64(80) {
		t.Fatal("retry changed a valid task", got)
	}
}
