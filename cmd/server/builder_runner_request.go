package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func runnerTaskRequests(request string, names []string) []string {
	if len(names) == 1 {
		return []string{request}
	}
	if parts := findTaskSeparator.Split(request, -1); len(parts) == len(names) {
		return parts
	}
	scopes := make([]string, len(names))
	var starts []int
	for _, match := range runnerID.FindAllStringIndex(request, -1) {
		id := request[match[0]:match[1]]
		for _, name := range names {
			if name == id {
				starts = append(starts, match[0])
				break
			}
		}
	}
	if len(starts) != len(names) {
		return scopes
	}
	starts[0] = 0
	starts = append(starts, len(request))
	for i := range scopes {
		scopes[i] = request[starts[i]:starts[i+1]]
	}
	return scopes
}

var runnerPathToken = regexp.MustCompile(quotedRequestDirectory.String() + `|` + requestPath.String())

func runnerRequestPaths(request string) []string {
	var paths []string
	for _, span := range runnerRequestPathSpans(request) {
		paths = append(paths, request[span[0]:span[1]])
	}
	return paths
}

func runnerRequestPathSpans(request string) [][2]int {
	var spans [][2]int
	for _, m := range runnerPathToken.FindAllStringSubmatchIndex(request, -1) {
		if m[2] >= 0 {
			spans = append(spans, [2]int{m[2], m[3]})
			continue
		}
		previous, _ := utf8.DecodeLastRuneInString(request[:m[0]])
		path := request[m[0]:m[1]]
		if (m[0] == 0 || unicode.IsSpace(previous) || strings.ContainsRune("([,=:、，", previous)) && !strings.HasPrefix(path, "//") {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	return spans
}

func runnerOptionValue(args map[string]any, optionPath string) any {
	var value any = args
	for _, part := range strings.Split(strings.NewReplacer("[", ".", "]", "").Replace(optionPath), ".") {
		switch current := value.(type) {
		case map[string]any:
			value = current[part]
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current) {
				return nil
			}
			value = current[index]
		default:
			return nil
		}
	}
	return value
}

// A retry can recover an omitted required value only if the user's own task
// text supports it. Numbers and booleans need an option label so a task number
// or an unrelated count cannot be interpreted as an option value.
func runnerRequiredValueInRequest(args map[string]any, optionPath, request string) bool {
	key := optionPath[strings.LastIndex(optionPath, ".")+1:]
	if bracket := strings.IndexByte(key, '['); bracket >= 0 {
		key = key[:bracket]
	}
	value := runnerOptionValue(args, optionPath)
	if key == "kind" && strings.HasSuffix(optionPath, "].kind") {
		listPath := strings.TrimSuffix(optionPath, "].kind")
		if start := strings.LastIndexByte(listPath, '['); start >= 0 {
			index, err := strconv.Atoi(listPath[start+1:])
			clauses := runnerPathClauses(request, runnerRequestPaths(request))
			if err == nil && index >= 0 && index < len(clauses) {
				if kind := runnerExplicitKind(clauses[index]); kind != "" && value == kind {
					return true
				}
			}
		}
	}
	return !ambiguousPathKind.MatchString(request) && runnerValueExplicit(value, key, request)
}

var runnerClarificationIntent = regexp.MustCompile(`미정|미지정|정하지\s*않|정해지지\s*않|먼저\s*(?:확인|물어)`)

func runnerUnconfirmedOptions(args map[string]any, docs map[string]ansibleOptionDoc, request string) []string {
	var unconfirmed []string
	clarify := runnerClarificationIntent.MatchString(request)
	for key, option := range docs {
		if option.Required && (clarify || (key == "port" && option.Type == "int")) && !runnerRequiredValueInRequest(args, key, request) {
			unconfirmed = append(unconfirmed, key)
		}
	}
	sort.Strings(unconfirmed)
	return unconfirmed
}

func runnerValueExplicit(value any, key, request string) bool {
	switch x := value.(type) {
	case string:
		if x == "" {
			return false
		}
		if strings.HasPrefix(x, "/") {
			for _, path := range runnerRequestPaths(request) {
				if x == path {
					return true
				}
			}
			return false
		}
		return regexp.MustCompile(`(?:^|[^\pL\pN_./+-])` + regexp.QuoteMeta(x) + `(?:$|[^A-Za-z0-9_./+-])`).MatchString(request)
	case float64, bool:
		label := regexp.QuoteMeta(key)
		if key == "port" {
			label = `(?:port|포트)`
		}
		literal := regexp.QuoteMeta(fmt.Sprint(x))
		return regexp.MustCompile(`(?i)(?:^|[^\pL\pN_.+-])(?:` + label + `\s*(?:는|은|이|가|:|=)?\s*` + literal + `|` +
			literal + `\s*(?:번\s*)?` + label + `)(?:$|[^A-Za-z0-9_.+-])`).MatchString(request)
	case []any:
		for _, item := range x {
			if !runnerValueExplicit(item, key, request) {
				return false
			}
		}
		return len(x) > 0
	case map[string]any:
		for name, item := range x {
			if !runnerValueExplicit(item, name, request) {
				return false
			}
		}
		return len(x) > 0
	default:
		return false
	}
}
