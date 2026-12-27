package main

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

var errFindPathClarification = errors.New("어느 디렉터리에서 파일을 찾을까요? 조회할 디렉터리의 절대 경로를 AI 조립 요청에 알려 주세요.")

var explicitFindModule = regexp.MustCompile(`(?i)\bansible\.builtin\.find\b|\bfind\s*모듈`)
var requestDirectory = regexp.MustCompile(`(?:^|[\s"'\x60(\[,=:])(/[A-Za-z0-9._+-]+(?:/[A-Za-z0-9._+-]+)*/?)`)
var rootRequestDirectory = regexp.MustCompile(`(?:^|[\s(\[,=:])/(?:$|[\s)\],])`)
var quotedRequestDirectory = regexp.MustCompile(`["'\x60](/[^"'\x60\r\n{}]+)["'\x60]`)
var findTaskSeparator = regexp.MustCompile(`\s*(?:이어서|그다음|그 다음)\s*`)

func findRequestDirectories(request string) map[string]bool {
	paths := map[string]bool{}
	for _, match := range quotedRequestDirectory.FindAllStringSubmatch(request, -1) {
		paths[match[1]] = true
	}
	unquoted := quotedRequestDirectory.ReplaceAllString(request, " ")
	if rootRequestDirectory.MatchString(unquoted) {
		paths["/"] = true
	}
	for _, match := range requestDirectory.FindAllStringSubmatch(unquoted, -1) {
		paths[match[1]] = true
	}
	return paths
}

// These phrases express constraints, not defaults for ambiguous requests.
func explicitFindOptions(request string) map[string]any {
	options := map[string]any{}
	paths := findRequestDirectories(request)
	if len(paths) == 2 && (strings.Contains(request, "두 곳") || strings.Contains(request, "두 위치") || strings.Contains(request, "두 경로")) {
		ordered := make([]string, 0, len(paths))
		for path := range paths {
			ordered = append(ordered, path)
		}
		sort.Strings(ordered)
		values := make([]any, len(ordered))
		for i, path := range ordered {
			values[i] = path
		}
		options["paths"] = values
		if strings.Contains(request, "일반 파일") {
			options["file_type"] = "file"
		}
	}
	if strings.Contains(request, "심볼릭 링크만") {
		options["file_type"] = "link"
		if strings.Contains(request, "따라가지") || strings.Contains(request, "따라가거나") {
			options["follow"] = false
		}
	}
	if strings.Contains(request, "바로 아래") || strings.Contains(request, "한 단계만") {
		options["recurse"] = false
	}
	// Apply this repair only to the two supported request patterns.
	if options["file_type"] == nil {
		return nil
	}
	return options
}

func checkExplicitFindOptions(in builderInput, repair bool) error {
	const module = "ansible.builtin.find"
	wanted := explicitFindOptions(in.Request)
	if len(wanted) == 0 || len(in.Blocks) != 1 {
		return nil
	}
	block := &in.Blocks[0]
	if block.Module != "find" && block.Module != module {
		return nil
	}
	if !repair {
		for key, value := range wanted {
			actual := block.Options[key]
			if key == "paths" {
				paths, _ := actual.([]any)
				required := value.([]any)
				if len(paths) == len(required) {
					seen := map[string]bool{}
					for _, path := range paths {
						if s, ok := path.(string); ok {
							seen[s] = true
						}
					}
					if seen[required[0].(string)] && seen[required[1].(string)] {
						continue
					}
				}
			}
			if !reflect.DeepEqual(actual, value) {
				return &builderOptionError{module, "options", "preserve all explicitly requested find constraints for paths, file_type, recurse and follow"}
			}
		}
		return nil
	}
	if block.Options == nil {
		block.Options = map[string]any{}
	}
	if block.Options["paths"] == nil && len(findRequestDirectories(in.Request)) == 1 {
		for path := range findRequestDirectories(in.Request) {
			block.Options["paths"] = []any{path}
		}
	}
	// Depth is redundant when the request requires a nonrecursive scan.
	if wanted["recurse"] == false {
		delete(block.Options, "depth")
	}
	for key, value := range wanted {
		block.Options[key] = value
	}
	block.Module = module
	return nil
}

func rebuildExplicitFind(in builderInput) ([]builderBlock, generationResult, error) {
	blocks := explicitFindPair(in.Request)
	if len(blocks) == 0 {
		block, err := explicitFindBlock(in.Request)
		if err != nil {
			return nil, generationResult{}, err
		}
		blocks = []builderBlock{block}
	}
	in.Blocks = blocks
	if err := checkFindRequestPaths(in); err != nil {
		return nil, generationResult{}, err
	}
	preview, err := builderYAML(in)
	return in.Blocks, preview, err
}

func explicitFindPair(request string) []builderBlock {
	parts := findTaskSeparator.Split(request, -1)
	if len(parts) != 2 {
		return nil
	}
	first, err := explicitFindBlock(parts[0])
	if err != nil {
		return nil
	}
	second, err := explicitFindBlock(parts[1])
	if err != nil || first.Options["file_type"] == second.Options["file_type"] {
		return nil
	}
	return []builderBlock{first, second}
}

type findPathQuestion struct {
	task    int
	missing int
	text    string
}

func findPairQuestions(request string) []findPathQuestion {
	parts := findTaskSeparator.Split(request, -1)
	if len(parts) != 2 {
		return nil
	}
	var kinds [2]string
	var questions []findPathQuestion
	for i, part := range parts {
		if !strings.Contains(part, "바로 아래") && !strings.Contains(part, "한 단계만") {
			return nil
		}
		if !strings.Contains(part, "조회") && !strings.Contains(part, "목록") {
			return nil
		}
		paths := len(findRequestDirectories(part))
		switch {
		case strings.Contains(part, "심볼릭 링크만") && paths <= 1:
			kinds[i] = "link"
			if paths == 0 {
				questions = append(questions, findPathQuestion{i + 1, 1, fmt.Sprintf("Task %d (심볼릭 링크 조회)는 어느 디렉터리에서 실행할까요?", i+1)})
			}
		case strings.Contains(part, "일반 파일") && paths <= 2 &&
			(strings.Contains(part, "두 곳") || strings.Contains(part, "두 위치") || strings.Contains(part, "두 경로")):
			kinds[i] = "file"
			if paths < 2 {
				questions = append(questions, findPathQuestion{i + 1, 2 - paths, fmt.Sprintf("Task %d (일반 파일 조회)에 필요한 디렉터리 절대 경로 %d개는 무엇인가요?", i+1, 2-paths)})
			}
		default:
			return nil
		}
	}
	if kinds[0] == kinds[1] {
		return nil
	}
	return questions
}

func clarifyFindPair(request string) string {
	var questions []string
	for _, question := range findPairQuestions(request) {
		questions = append(questions, question.text)
	}
	if len(questions) == 0 {
		return ""
	}
	return strings.Join(questions, " ") + " 같은 입력창에 ‘Task 번호는 절대 경로’ 형식으로 답해 주세요."
}

var findAnswerPrefix = regexp.MustCompile(`(?i)^\s*(?:task\s*([12])|(?:작업\s*)?([12])번)\s*(?:은|는|:)?\s+(/[\s\S]*)$`)
var findAnswerPath = regexp.MustCompile(`^/(?:[A-Za-z0-9._+-]+(?:/[A-Za-z0-9._+-]+)*/?)?$`)
var findAnswerSeparator = regexp.MustCompile(`(?i)[,\r\n]\s*((?:task\s*\d+|(?:작업\s*)?\d+번))`)

func applyFindPathAnswers(request, answer string) (string, error) {
	start := 0
	for _, separator := range findAnswerSeparator.FindAllStringSubmatchIndex(answer, -1) {
		resolved, err := applyFindPathAnswer(request, strings.TrimSpace(answer[start:separator[0]]))
		if err != nil {
			return "", err
		}
		request = resolved
		start = separator[2]
	}
	return applyFindPathAnswer(request, strings.TrimSpace(answer[start:]))
}

func applyFindPathAnswer(request, answer string) (string, error) {
	match := findAnswerPrefix.FindStringSubmatch(answer)
	if match == nil {
		return "", errors.New("Task 번호와 조회할 디렉터리의 절대 경로를 입력해 주세요.")
	}
	task := 1
	if match[1] == "2" || match[2] == "2" {
		task = 2
	}
	for _, question := range findPairQuestions(request) {
		if question.task != task {
			continue
		}
		parts := findTaskSeparator.Split(request, -1)
		existing := findRequestDirectories(parts[task-1])
		var added []string
		for _, path := range strings.Fields(strings.NewReplacer(",", " ", "와", " ", "과", " ").Replace(match[3])) {
			if !findAnswerPath.MatchString(path) || existing[path] {
				return "", fmt.Errorf("Task %d에 아직 입력하지 않은 절대 경로만 알려 주세요.", task)
			}
			existing[path] = true
			added = append(added, path)
		}
		if len(added) == 0 || len(added) > question.missing {
			return "", fmt.Errorf("Task %d에 필요한 절대 경로는 %d개입니다.", task, question.missing)
		}
		parts[task-1] = strings.Join(added, " ") + " " + parts[task-1]
		return strings.Join(parts, " 이어서 "), nil
	}
	return "", fmt.Errorf("Task %d의 경로는 이미 확인됐습니다. 아직 경로가 빠진 Task 번호를 입력해 주세요.", task)
}

func explicitFindBlock(request string) (builderBlock, error) {
	options := explicitFindOptions(request)
	paths := findRequestDirectories(request)
	if options["recurse"] != false || (!strings.Contains(request, "조회") && !strings.Contains(request, "목록")) {
		return builderBlock{}, errors.New("no explicit find scope")
	}
	switch options["file_type"] {
	case "file":
		if options["paths"] == nil {
			return builderBlock{}, errors.New("multiple paths not confirmed")
		}
	case "link":
		if len(paths) != 1 || options["follow"] != false {
			return builderBlock{}, errors.New("link scope not confirmed")
		}
		for path := range paths {
			options["paths"] = []any{path}
		}
	default:
		return builderBlock{}, errors.New("no explicit find type")
	}
	return builderBlock{Module: "ansible.builtin.find", Options: options}, nil
}

func checkFindPair(actual, expected []builderBlock) error {
	mismatch := &builderOptionError{"ansible.builtin.find", "options", "use two separate find tasks in the requested order; do not mix their paths, file_type, recurse or follow options"}
	if len(actual) != len(expected) {
		return mismatch
	}
	for i, wanted := range expected {
		block := actual[i]
		if block.Module != wanted.Module || block.Role != "" || len(block.Options) != len(wanted.Options) {
			return mismatch
		}
		for key, value := range wanted.Options {
			if key != "paths" {
				if !reflect.DeepEqual(block.Options[key], value) {
					return mismatch
				}
				continue
			}
			paths, _ := block.Options[key].([]any)
			wantedPaths := value.([]any)
			if len(paths) != len(wantedPaths) {
				return mismatch
			}
			for _, path := range wantedPaths {
				found := false
				for _, actualPath := range paths {
					found = found || reflect.DeepEqual(path, actualPath)
				}
				if !found {
					return mismatch
				}
			}
		}
	}
	return nil
}

func checkFindRequestPaths(in builderInput) error {
	paths := findRequestDirectories(in.Request)
	for _, block := range in.Blocks {
		if block.Module != "find" && block.Module != "ansible.builtin.find" {
			continue
		}
		if len(paths) == 0 {
			return errFindPathClarification
		}
		values := []any{block.Value}
		if block.Module == "ansible.builtin.find" {
			values, _ = block.Options["paths"].([]any)
		}
		for _, item := range values {
			path, ok := item.(string)
			if ok && len(path) > 0 && path[0] == '/' && !paths[path] {
				return errFindPathClarification
			}
		}
	}
	return nil
}
