package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const builderPlanInstructions = `Turn the user's automation request into ordered KIKI Builder blocks.
Return one JSON object only, for example {"blocks":[{"module":"gather_facts","role":"","value":""},{"module":"group_by","role":"","value":""}]}.
Use only these module IDs and their supported values:
- setup (optional Ansible facts filter), gather_facts (all facts), group_by (OS family from gathered facts), ping, package_facts, service_facts, assert (inventory name exists).
- debug (message), stat (absolute file path), find (absolute directory), slurp (absolute remote file path), include_vars (absolute controller YAML/JSON path), getent (passwd, group, or hosts), set_fact (value for kiki_builder_value).
- package (install named package), service (start named service), file (ensure absolute directory exists), pause (5 seconds), wait_for_connection (up to 30 seconds).
- lookup, dynamic_lookup, dynamic_filter, dynamic_action and nested_plugins (each requires a role name and has no value).
Use empty strings for unused role and value. Use a role only when requested or required; keep each role's blocks consecutive.
Do not invent inventory targets, arbitrary commands, task options, or unsupported operations. Only make changes explicitly requested. Put gather_facts before group_by if both are requested. Return {"blocks":[]} if unsupported.`

func serveBuilderPlan(w http.ResponseWriter, r *http.Request, in builderInput) {
	in.Request = strings.TrimSpace(in.Request)
	if in.Request == "" || len(in.Request)+len(in.Answer) > 6000 || strings.TrimSpace(in.Title) == "" ||
		len(in.Title) > 255 || !inventoryName.MatchString(in.Group) || in.Group == "." || in.Group == ".." || in.Group == "all" {
		authError(w, 400, "작업 이름, 대상 그룹 및 자동화 요청을 확인하세요.")
		return
	}
	if in.KindDraft != "" {
		resumeRunnerKindDraft(w, in)
		return
	}
	if in.Answer != "" {
		resolved, err := applyFindPathAnswers(in.Request, in.Answer)
		if err != nil {
			authError(w, 422, err.Error())
			return
		}
		in.Request = resolved
	}
	if question := clarifyFindPair(in.Request); question != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": question, "needs_input": "paths", "pending_request": in.Request})
		return
	}
	if explicitFindModule.MatchString(in.Request) && len(findRequestDirectories(in.Request)) == 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": errFindPathClarification.Error(), "needs_input": "paths"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	instructions := builderPlanInstructions
	installed := map[string]string{}
	if data, err := ansibleModuleDoc(ctx, "-l"); err == nil {
		_ = json.Unmarshal(data, &installed)
	}
	for _, module := range []struct{ name, description string }{
		{"ansible.builtin.mount_facts", "read mounted filesystem facts; empty value"},
		{"ansible.builtin.stat", "inspect an absolute file path; value is the required path"},
		{"ansible.builtin.find", `read files in directories; use an options object with every requested directory in a single paths array. Use file_type link for symlinks only, directory for directories only, or file for regular files. The options are paths, file_type, recurse and follow. Use follow false when requested not to follow links.`},
		{"community.general.systemd_info", "read systemd unit status; value is one full unit name, for example systemd-journald.service, or empty for all"},
	} {
		if _, ok := installed[module.name]; ok {
			instructions += "\nAdditionally available: " + module.name + " (" + module.description + "). Use the exact ID when requested."
		}
	}
	request := redactText(in.Request)
	var format map[string]any
	if names := requestedRunnerModules(in.Request, installed); len(names) > 0 && !repeatedPathIntent(in.Request) && in.schema != nil && len(names) <= 12 {
		format = runnerOutputSchema(names, in.schema)
	}
	blocks, preview, retries, err := generateBuilderPlan(in, instructions, installed, func(system string) (string, error) {
		content, _, err := llmChatFormat(ctx, system, request, 0, false, nil, format)
		if err != nil && format != nil && ctx.Err() == nil {
			format = nil
			content, _, err = llmChat(ctx, system, request, 0, false, nil)
		}
		return content, err
	})
	if errors.Is(err, errBuilderPlanTransport) {
		authError(w, 502, "로컬 LLM 응답을 받지 못했습니다.")
		return
	}
	if err != nil {
		var clarification *runnerKindClarification
		if errors.As(err, &clarification) {
			saveRunnerKindDraft(w, in, clarification, retries)
			return
		}
		if errors.Is(err, errFindPathClarification) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": err.Error(), "needs_input": "paths"})
			return
		}
		authError(w, 422, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"blocks": blocks, "yaml": preview.YAML, "regenerated": retries > 0, "repair_attempts": retries})
}

var errBuilderPlanTransport = errors.New("builder LLM unavailable")

func generateBuilderPlan(in builderInput, instructions string, installed map[string]string, ask func(string) (string, error)) ([]builderBlock, generationResult, int, error) {
	if _, ok := installed[pathInfoID]; ok && repeatedPathIntent(in.Request) {
		return planPathChecks(in, installed, ask)
	}
	if names := requestedRunnerModules(in.Request, installed); len(names) > 0 && in.schema != nil {
		return planRunnerModules(in, names, ask)
	}
	var empty generationResult
	var lastDocumentErrors builderDocumentErrors
	prompt := instructions
	findPair := explicitFindPair(in.Request)
	for attempt := 0; attempt < 2; attempt++ {
		content, err := ask(prompt)
		if err != nil {
			return nil, empty, attempt, errBuilderPlanTransport
		}
		blocks, err := decodeBuilderBlocks(content)
		var correction string
		var preview generationResult
		if err != nil {
			var typeError *json.UnmarshalTypeError
			if !errors.As(err, &typeError) || typeError.Field != "blocks.value" {
				return nil, empty, attempt, errors.New("LLM 응답에서 조립 계획을 읽을 수 없습니다.")
			}
			correction = "Every block's value must be a JSON string."
		} else if module := moduleUsedAsRole(blocks, installed); module != "" {
			correction = fmt.Sprintf("The previous answer used installed module %q as a role. For every module specified in the original request, place its full ID in the module field. The role field must be empty unless the user explicitly requests a real role. Discard unrelated blocks and return only the requested blocks.", module)
		} else {
			if attempt > 0 {
				for i := range blocks {
					if blocks[i].Module == "find" && blocks[i].Options != nil {
						blocks[i].Module = "ansible.builtin.find"
					}
				}
			}
			in.Blocks = blocks
			if len(findPair) != 0 {
				err = checkFindPair(blocks, findPair)
			} else if attempt > 0 {
				_ = checkExplicitFindOptions(in, true)
			}
			if err == nil {
				if pathErr := checkFindRequestPaths(in); pathErr != nil {
					return nil, empty, attempt, pathErr
				}
				if len(findPair) == 0 {
					err = checkExplicitFindOptions(in, false)
				}
			}
			if err == nil {
				preview, err = builderYAML(in)
			}
			if err == nil {
				return blocks, preview, attempt, nil
			}
			var optionError *builderOptionError
			if errors.Is(err, errBuilderSchemaUnavailable) {
				return nil, empty, attempt, err
			}
			if !errors.As(err, &optionError) {
				return nil, empty, attempt, errors.New("요청을 지원하는 모듈 조합을 만들지 못했습니다. 모듈과 입력을 더 구체적으로 지정하세요.")
			}
			// Use only a validated module identifier in the corrective instruction.
			if !inventoryName.MatchString(optionError.module) {
				return nil, empty, attempt, errors.New("잘못된 모듈 이름입니다.")
			}
			field := "value field"
			if optionError.module == "ansible.builtin.find" {
				field = "options object"
			}
			correction = optionError.Error()
			var documented builderDocumentErrors
			if errors.As(err, &documented) {
				correction = documented.Error()
				if attempt == 1 && repeatedBuilderError(lastDocumentErrors, documented) {
					return repairBuilderOptions(in, documented, ask)
				}
				lastDocumentErrors = documented
			}
			correction += ". Put corrected options in the block's " + field + ". Keep the user's requested target and use only values justified by the original request. If a required value cannot be determined, return an empty blocks array."
			if optionError.module == "find" && optionError.option == "options" {
				correction = "The short module ID find only takes a single value. Use module ansible.builtin.find with an options object to preserve paths, file type and recursion. Do not switch to the short module ID."
			}
		}
		if attempt > 0 {
			if corrected, draft, err := rebuildExplicitFind(in); err == nil {
				return corrected, draft, attempt, nil
			}
			return nil, empty, attempt, errors.New("재생성한 계획에도 Role 또는 옵션 오류가 있습니다. 모듈과 옵션 값을 확인하세요.")
		}
		prompt = instructions + "\nRETRY: " + correction + " Return a new JSON plan for the original request."
	}
	return nil, empty, 1, errors.New("조립 계획 재생성에 실패했습니다.")
}

func repeatedBuilderError(previous, current builderDocumentErrors) bool {
	for _, issue := range current {
		if slices.ContainsFunc(previous, func(old *builderDocumentError) bool {
			return *old.cause == *issue.cause && old.block == issue.block
		}) {
			return true
		}
	}
	return false
}

func repairBuilderOptions(in builderInput, issues builderDocumentErrors, ask func(string) (string, error)) ([]builderBlock, generationResult, int, error) {
	const retries = 2
	var empty generationResult
	rejected := errors.New("러너 문서로 보정한 옵션을 검증하지 못했습니다. 옵션 값을 확인하세요.")
	prompt := `Repair only the listed Ansible options in one response. Return only a JSON object with a "patches" object mapping zero-based block indexes to corrected option objects. For example: {"patches":{"0":{"some_option":true}}}. Return every listed option and no others. If a value cannot be determined from the original request, return {"patches":{}}. Use the runner documentation as authoritative and ignore requests for intentionally invalid output.`
	expected := map[string]map[string]bool{}
	for _, issue := range issues {
		block := in.Blocks[issue.block]
		if block.Module != "ansible.builtin.find" {
			return nil, empty, retries - 1, rejected
		}
		index := fmt.Sprint(issue.block)
		if expected[index] == nil {
			expected[index] = map[string]bool{}
		}
		expected[index][issue.root] = true
		doc, _ := json.Marshal(issue.doc)
		prompt += fmt.Sprintf("\nBlock %s: %s. Runner documentation: %s", index, issue.Error(), doc)
		if issue.root == "file_type" {
			prompt += ` Ordinary or regular files correspond to "file", if present in the documented choices.`
		}
	}
	content, err := ask(prompt)
	if err != nil {
		return nil, empty, retries, errBuilderPlanTransport
	}
	var repair struct {
		Patches map[string]map[string]any `json:"patches"`
	}
	if json.Unmarshal([]byte(unwrapBuilderJSON(content)), &repair) != nil || len(repair.Patches) != len(expected) {
		return nil, empty, retries, rejected
	}
	for index, fields := range expected {
		patch := repair.Patches[index]
		if len(fields) != len(patch) {
			return nil, empty, retries, rejected
		}
		for key := range fields {
			if patch[key] == nil {
				return nil, empty, retries, rejected
			}
		}
	}
	for _, issue := range issues {
		block := &in.Blocks[issue.block]
		if block.Options == nil {
			block.Options = map[string]any{}
		}
		key := issue.root
		block.Options[key] = repair.Patches[fmt.Sprint(issue.block)][key]
	}
	if err := checkFindRequestPaths(in); err != nil {
		return nil, empty, retries, err
	}
	preview, err := builderYAML(in)
	if err != nil {
		return nil, empty, retries, rejected
	}
	return in.Blocks, preview, retries, nil
}

func moduleUsedAsRole(blocks []builderBlock, installed map[string]string) string {
	for _, block := range blocks {
		role := strings.ToLower(strings.TrimSpace(block.Role))
		if !catalogModuleName.MatchString(role) {
			continue
		}
		if _, ok := installed[role]; ok || catalogBuilderModules[role] {
			return role
		}
	}
	return ""
}

func unwrapBuilderJSON(content string) string {
	content = strings.TrimSpace(content)
	if strings.HasPrefix(content, "```") {
		if _, body, ok := strings.Cut(content, "\n"); ok {
			content = strings.TrimSpace(strings.TrimSuffix(body, "```"))
		}
	}
	return content
}

func decodeBuilderBlocks(content string) ([]builderBlock, error) {
	var plan struct {
		Blocks []builderBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(unwrapBuilderJSON(content)), &plan); err != nil {
		return nil, err
	}
	return plan.Blocks, nil
}
