package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func runnerKindTestInput(request string) builderInput {
	return builderInput{Title: "종류 확인", Inventory: "lab", Group: "qa", Request: request, owner: "qa-user",
		schema: func(module string) (ansibleModuleSchema, error) {
			if module == "lab.inspect.port_info" {
				return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{"port": {Type: "int", Required: true}}}, nil
			}
			return ansibleModuleSchema{Options: map[string]ansibleOptionDoc{
				"paths": {Type: "list", Elements: "dict", Required: true, Suboptions: map[string]ansibleOptionDoc{
					"path": {Type: "path", Required: true}, "name": {Type: "str"},
					"kind": {Type: "str", Required: true, Choices: moduleChoices{"file", "directory", "link"}},
				}},
			}}, nil
		}}
}

func TestMixedRunnerUnwrapsAssignedModuleOnce(t *testing.T) {
	names := []string{"lab.inspect.paths_info", "lab.inspect.port_info"}
	in := runnerKindTestInput(names[0] + " 모듈로 /etc/hosts 일반 파일을 조회해줘. 이어서 " + names[1] + " 모듈로 포트 443을 확인해줘.")
	const wrapped = `{"options":[{"lab.inspect.paths_info":{"paths":[{"path":"/etc/hosts","kind":"file"}]}},{"lab.inspect.port_info":{"port":443}}]}`
	blocks, preview, retries, err := planRunnerModules(in, names, func(string) (string, error) { return wrapped, nil })
	if err != nil || retries != 0 || len(blocks) != 2 || !strings.Contains(preview.YAML, "port: 443") {
		t.Fatal(err, retries, preview.YAML)
	}
	for _, invalid := range []string{
		strings.Replace(wrapped, `"lab.inspect.port_info"`, `"other.inspect.port_info"`, 1),
		strings.Replace(wrapped, `"port":443`, `"port":443,"token":"test"`, 1),
		strings.Replace(wrapped, `"lab.inspect.port_info":{"port":443}`, `"lab.inspect.port_info":{"port":443},"port":80`, 1),
	} {
		if _, _, _, err := planRunnerModules(in, names, func(string) (string, error) { return invalid, nil }); err == nil {
			t.Fatal("accepted an invalid wrapper or undocumented option")
		}
	}
}

func TestRunnerKindQuestionAndAnswerPreserveConfirmedOptions(t *testing.T) {
	const module = "lab.inspect.paths_info"
	in := runnerKindTestInput(module + " 모듈로 /etc/hosts 일반 파일을 확인하고 호스트 설정으로 표시해줘. 이어서 " + module + " 모듈로 /var/log를 확인할 텐데 종류는 미정이니 먼저 물어봐줘.")
	const guessed = `{"options":[{"paths":[{"path":"/etc/hosts","kind":"file","name":"호스트 설정"}]},{"paths":[{"path":"/var/log","kind":"directory"}]}]}`
	_, _, retries, err := planRunnerModules(in, []string{module, module}, func(string) (string, error) { return guessed, nil })
	var question *runnerKindClarification
	if !errors.As(err, &question) || retries != 0 || len(question.questions) != 1 || !strings.Contains(question.Error(), "Task 2의 /var/log") {
		t.Fatal(err, retries)
	}
	response := httptest.NewRecorder()
	saveRunnerKindDraft(response, in, question, retries)
	var pending struct {
		Draft string `json:"kind_draft"`
	}
	if response.Code != 422 || json.Unmarshal(response.Body.Bytes(), &pending) != nil || pending.Draft == "" {
		t.Fatal(response.Code, response.Body.String())
	}
	in.KindDraft, in.Answer = pending.Draft, "디렉터리"
	other := in
	other.owner = "other-user"
	response = httptest.NewRecorder()
	resumeRunnerKindDraft(response, other)
	if response.Code != 409 {
		t.Fatal("draft accepted for another user")
	}
	invalid := in
	invalid.Answer = "경로 없음"
	response = httptest.NewRecorder()
	resumeRunnerKindDraft(response, invalid)
	if response.Code != 422 || !strings.Contains(response.Body.String(), pending.Draft) {
		t.Fatal("invalid answer lost the draft")
	}
	response = httptest.NewRecorder()
	serveBuilderPlan(response, httptest.NewRequest("POST", "/", nil), in)
	var result struct {
		Blocks []builderBlock `json:"blocks"`
		YAML   string         `json:"yaml"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Blocks) != 2 {
		t.Fatal(response.Code, response.Body.String())
	}
	if !reflect.DeepEqual(result.Blocks[0].Options, question.blocks[0].Options) ||
		!strings.Contains(result.YAML, "kind: directory") || !strings.Contains(result.YAML, "path: /var/log") {
		t.Fatal(result.YAML)
	}
	response = httptest.NewRecorder()
	resumeRunnerKindDraft(response, in)
	if response.Code != 409 {
		t.Fatal("consumed draft accepted again")
	}
}
