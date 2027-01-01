package main

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type runnerKindQuestion struct {
	task, row int
	option    string
	path      string
	choices   []string
}

func (q runnerKindQuestion) optionPath() string {
	return fmt.Sprintf("%s[%d].kind", q.option, q.row)
}

func (q runnerKindQuestion) prompt() string {
	labels := map[string]string{"file": "일반 파일", "directory": "디렉터리", "link": "심볼릭 링크"}
	choices := make([]string, 0, len(q.choices))
	for _, choice := range q.choices {
		choices = append(choices, labels[choice])
	}
	return fmt.Sprintf("Task %d의 %s은(는) 어떤 종류인가요? %s 중 하나를 입력해 주세요.", q.task+1, q.path, strings.Join(choices, " · "))
}

func runnerKindValue(label string) string {
	switch strings.Join(strings.Fields(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(label), "."))), " ") {
	case "파일", "일반 파일", "일반파일", "file":
		return "file"
	case "폴더", "디렉토리", "디렉터리", "directory":
		return "directory"
	case "심볼릭 링크", "심벌릭 링크", "심볼릭링크", "심벌릭링크", "link":
		return "link"
	default:
		return ""
	}
}

var runnerKindLabel = regexp.MustCompile(requestKind.String() + `|(?i:\b(?:file|directory|link)\b)`)

func runnerExplicitKind(clause string) string {
	kinds := runnerKindLabel.FindAllString(clause, -1)
	if len(kinds) != 1 || ambiguousPathKind.MatchString(clause) {
		return ""
	}
	return runnerKindValue(kinds[0])
}

func runnerPathClauses(request string, paths []string) []string {
	clauses := make([]string, 0, len(paths))
	start := 0
	for i, path := range paths {
		at := strings.Index(request[start:], path)
		if at < 0 {
			return nil
		}
		start += at + len(path)
		end := len(request)
		if i+1 < len(paths) {
			next := strings.Index(request[start:], paths[i+1])
			if next < 0 {
				return nil
			}
			end = start + next
		}
		clauses = append(clauses, request[start:end])
	}
	return clauses
}

func runnerMissingKinds(task int, args map[string]any, docs map[string]ansibleOptionDoc, request string) []runnerKindQuestion {
	key := runnerNestedPathOption(docs)
	kind := docs[key].Suboptions["kind"]
	if !kind.Required || kind.Type != "str" || len(kind.Choices) == 0 {
		return nil
	}
	var choices []string
	for _, value := range kind.Choices {
		choice, ok := value.(string)
		if !ok || runnerKindValue(choice) != choice || choice == "" {
			return nil
		}
		choices = append(choices, choice)
	}
	paths := runnerRequestPaths(request)
	rows, _ := args[key].([]any)
	if len(rows) != len(paths) {
		return nil
	}
	clauses := runnerPathClauses(request, paths)
	hasKind := runnerKindLabel.MatchString(request)
	var questions []runnerKindQuestion
	for i, clause := range clauses {
		row, _ := rows[i].(map[string]any)
		if row["path"] != paths[i] || runnerExplicitKind(clause) != "" {
			continue
		}
		if row["kind"] == nil || !hasKind || runnerClarificationIntent.MatchString(clause) {
			delete(row, "kind")
			questions = append(questions, runnerKindQuestion{task, i, key, paths[i], choices})
		}
	}
	return questions
}

type runnerKindClarification struct {
	blocks    []builderBlock
	questions []runnerKindQuestion
}

func (e *runnerKindClarification) Error() string { return e.questions[0].prompt() }

type pendingRunnerKind struct {
	*runnerKindClarification
	owner, title, inventory, group, request string
	retries                                 int
	expires                                 time.Time
}

var pendingRunnerKinds = struct {
	sync.Mutex
	values map[string]pendingRunnerKind
}{values: make(map[string]pendingRunnerKind)}

func sendRunnerKindQuestion(w http.ResponseWriter, id, request, detail string) {
	writeJSON(w, 422, map[string]any{"detail": detail, "needs_input": "kind", "pending_request": request, "kind_draft": id})
}

func saveRunnerKindDraft(w http.ResponseWriter, in builderInput, clarification *runnerKindClarification, retries int) {
	id, err := randomHex(24)
	if err != nil {
		authError(w, 500, "조립 초안을 저장하지 못했습니다.")
		return
	}
	now := time.Now()
	draft := pendingRunnerKind{clarification, in.owner, in.Title, in.Inventory, in.Group, in.Request, retries, now.Add(10 * time.Minute)}
	pendingRunnerKinds.Lock()
	for key, value := range pendingRunnerKinds.values {
		if !value.expires.After(now) {
			delete(pendingRunnerKinds.values, key)
		}
	}
	if len(pendingRunnerKinds.values) >= 64 {
		pendingRunnerKinds.Unlock()
		authError(w, 429, "대기 중인 조립 초안이 많습니다. 잠시 후 다시 요청해 주세요.")
		return
	}
	detail := draft.Error()
	pendingRunnerKinds.values[id] = draft
	pendingRunnerKinds.Unlock()
	sendRunnerKindQuestion(w, id, draft.request, detail)
}

func resumeRunnerKindDraft(w http.ResponseWriter, in builderInput) {
	pendingRunnerKinds.Lock()
	draft, ok := pendingRunnerKinds.values[in.KindDraft]
	if !ok || !draft.expires.After(time.Now()) || draft.owner != in.owner || draft.title != in.Title ||
		draft.inventory != in.Inventory || draft.group != in.Group || draft.request != in.Request {
		pendingRunnerKinds.Unlock()
		writeJSON(w, 409, map[string]any{"detail": "조립 초안이 만료되었거나 대상이 바뀌었습니다. 처음 요청을 다시 입력해 주세요.", "draft_expired": true})
		return
	}
	q := draft.questions[0]
	value := runnerKindValue(in.Answer)
	if !slices.Contains(q.choices, value) {
		pendingRunnerKinds.Unlock()
		sendRunnerKindQuestion(w, in.KindDraft, draft.request, q.prompt())
		return
	}
	delete(pendingRunnerKinds.values, in.KindDraft)
	rows := draft.blocks[q.task].Options[q.option].([]any)
	rows[q.row].(map[string]any)["kind"] = value
	draft.questions = draft.questions[1:]
	pendingRunnerKinds.Unlock()
	if len(draft.questions) > 0 {
		saveRunnerKindDraft(w, in, draft.runnerKindClarification, draft.retries)
		return
	}
	in.Request = ""
	in.Blocks = draft.blocks
	preview, err := builderYAML(in)
	if err != nil {
		authError(w, 422, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"blocks": in.Blocks, "yaml": preview.YAML, "regenerated": draft.retries > 0, "repair_attempts": draft.retries})
}
