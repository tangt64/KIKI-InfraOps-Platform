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
