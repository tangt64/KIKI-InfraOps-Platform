package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"reflect"
	"regexp"
	"strings"
)

const pathInfoID = "kiki.formtest.path_info"

var requestPath = regexp.MustCompile(`/[a-zA-Z0-9_./-]+`)
var requestKind = regexp.MustCompile(`디렉토리|디렉터리|폴더|일반\s*파일|파일|심(?:볼|벌)릭\s*링크`)
var ambiguousPathKind = regexp.MustCompile(`아니|아닌|말고|제외|둘\s*다|또는|혹은|모르`)

func repeatedPathIntent(s string) bool {
	if strings.Contains(s, pathInfoID) {
		return true
	}
	return !explicitFindModule.MatchString(s) && len(requestPath.FindAllString(s, 2)) == 2 &&
		(strings.Contains(s, "종류") || strings.Contains(s, "유형") || strings.Contains(s, "맞는지")) &&
		(strings.Contains(s, "확인") || strings.Contains(s, "조회") || strings.Contains(s, "검사"))
}

func requestedChecks(s string) ([]any, error) {
	matches := requestPath.FindAllStringIndex(s, -1)
	if len(matches) == 0 || len(matches) > 50 {
		return nil, errors.New("조회할 경로를 1~50개 지정해 주세요.")
	}
	rows := make([]any, 0, len(matches))
	for i, m := range matches {
		end := len(s)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		p := strings.TrimSuffix(s[m[0]:m[1]], ".")
		clause := s[m[1]:end]
		kinds := requestKind.FindAllString(clause, -1)
		if len(kinds) != 1 || ambiguousPathKind.MatchString(clause) {
			return nil, fmt.Errorf("%d번 경로 %s 뒤에 예상 종류를 디렉터리, 일반 파일, 심볼릭 링크 중 하나로 명시해 주세요.", i+1, p)
		}
		if p != "/etc" && p != "/etc/hosts" && p != "/usr/bin" && p != "/var/log" {
			return nil, fmt.Errorf("테스트 조회 범위 밖의 경로입니다. %s", p)
		}
		kind := "directory"
		switch {
		case strings.HasSuffix(kinds[0], "파일"):
			kind = "file"
		case strings.HasSuffix(kinds[0], "링크"):
			kind = "link"
		}
		rows = append(rows, map[string]any{"name": path.Base(p), "path": p, "kind": kind})
	}
	return rows, nil
}

func planPathChecks(in builderInput, installed map[string]string, ask func(string) (string, error)) ([]builderBlock, generationResult, int, error) {
	var empty generationResult
	rows, err := requestedChecks(in.Request)
	if err != nil {
		return nil, empty, 0, err
	}
	if _, ok := installed[pathInfoID]; !ok || in.schema == nil {
		return nil, empty, 0, errBuilderSchemaUnavailable
	}
	doc, err := in.schema(pathInfoID)
	if err != nil {
		return nil, empty, 0, err
	}
	spec := doc.Options["paths"]
	if spec.Type != "list" || spec.Elements != "dict" || len(spec.Suboptions) == 0 {
		return nil, empty, 0, errBuilderSchemaUnavailable
	}
	build := func(options map[string]any, attempt int) ([]builderBlock, generationResult, int, error) {
		// The fixed read-only module must pass the same runner validation as
		// manual assembly, including when the request supplies all corrections.
		if issues, err := validateBuilderSchema(0, pathInfoID, options, doc); err != nil {
			return nil, empty, attempt, err
		} else if len(issues) > 0 {
			return nil, empty, attempt, issues
		}
		in.Request = ""
		in.Blocks = []builderBlock{{Module: pathInfoID, Options: options}}
		preview, err := builderYAML(in)
		return in.Blocks, preview, attempt, err
	}
	prompt := fmt.Sprintf("For each absolute path in the Korean request classify the expected type. 디렉터리 or 폴더 = directory, 파일 or 일반 파일 = file, 심볼릭 링크 = link. Output exactly %d comma-separated English type labels in order. No paths, explanation, JSON or Markdown.", len(rows))
	for attempt := 0; attempt < 2; attempt++ {
		content, err := ask(prompt)
		if err != nil {
			return nil, empty, attempt, errBuilderPlanTransport
		}
		var options map[string]any
		decoded := json.Unmarshal([]byte(unwrapBuilderJSON(content)), &options) == nil
		if items, ok := options["paths"].([]any); ok {
			for _, item := range items {
				if row, ok := item.(map[string]any); ok {
					if p, ok := row["path"].(string); ok {
						row["name"] = path.Base(p)
					}
				}
			}
		}
		if !decoded {
			kinds := strings.FieldsFunc(strings.TrimSpace(content), func(r rune) bool { return strings.ContainsRune(", \n\t", r) })
			if len(kinds) == len(rows) {
				items := make([]any, len(rows))
				for i, k := range kinds {
					p := rows[i].(map[string]any)["path"].(string)
					items[i] = map[string]any{"path": p, "name": path.Base(p), "kind": k}
				}
				options = map[string]any{"paths": items}
				decoded = true
			}
		}
		if decoded && len(options) == 1 && reflect.DeepEqual(options["paths"], rows) {
			return build(options, attempt)
		}
		prompt += " The previous answer did not match. Check each label against the immediately preceding path in the original request."
	}
	// requestedChecks has already rejected ambiguous types and paths outside
	// the allowed read-only scope. Use those exact values after a failed retry.
	return build(map[string]any{"paths": rows}, 1)
}
