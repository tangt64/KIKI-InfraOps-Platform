package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Only observations from probeSummary may supply factual claims. Each model
// choice binds a possible explanation to its corresponding read-only check.
func probeChoices(role, facts string) map[string]string {
	if role == "critic" {
		return map[string]string{
			"단일 시점의 점검만으로 지속 여부를 알 수 없습니다.":           "시간대별 응답 이력과 오류율을 비교하세요.",
			"상태 점검 경로만으로 실제 사용자 요청의 성공 여부를 알 수 없습니다.": "같은 시각의 사용자 요청 로그와 상태 점검 기록을 대조하세요.",
			"응답 코드만으로 어느 구성 요소가 응답했는지 확인하기 어렵습니다.":    "프록시와 애플리케이션의 요청 기록을 대조하세요.",
		}
	}
	choices := map[string]string{
		"점검 경로와 실제 서비스 경로의 동작이 다를 수 있습니다.": "상태 점검 설정과 요청 경로별 응답 기록을 비교하세요.",
		"일시적인 상태 변화일 수 있습니다.":              "점검 전후의 응답 이력과 배포 시각을 비교하세요.",
	}
	if strings.Contains(facts, "HTTP 503") {
		choices["의존 서비스가 준비되지 않았을 가능성이 있습니다."] = "같은 시각의 애플리케이션 로그에서 의존 서비스 연결 오류를 확인하세요."
		choices["요청이 일시적으로 처리 용량을 넘었을 수 있습니다."] = "점검 시각의 요청량과 대기열 길이를 확인하세요."
	}
	if strings.Contains(facts, "응답 코드 없음") {
		choices["접속 경로에 문제가 있을 수 있습니다."] = "포트 수신 상태와 연결 실패 기록을 확인하세요."
	}
	return choices
}

func probeSelection(raw string, choices map[string]string) string {
	var reply map[string]string
	if json.Unmarshal([]byte(raw), &reply) != nil || len(reply) != 1 || choices[reply["choice"]] == "" {
		return ""
	}
	return reply["choice"]
}

func httpAdvice(parent context.Context, role, facts, previous, fallback string) map[string]any {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	start := time.Now()
	choices := probeChoices(role, facts)
	names := make([]string, 0, len(choices))
	for name := range choices {
		names = append(names, name)
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"choice"}, "properties": map[string]any{"choice": map[string]any{"type": "string", "enum": names}}}
	prompt, label := "관찰값에 가장 적합한 가설을 선택하세요.", "가설"
	if role == "critic" {
		prompt, label = "관찰값과 가설을 검토하고 가장 중요한 근거의 한계를 선택하세요.", "검증 한계"
	}
	data, _ := json.Marshal(map[string]any{"관찰": facts, "이전 진단": previous, "후보와 확인 방법": choices})
	for attempt := 1; attempt <= 2; attempt++ {
		raw, _, err := llmChatFormat(ctx, prompt+" 후보의 키 하나를 그대로 choice에 담으세요.", string(data), 0, false, nil, schema)
		if err != nil {
			return map[string]any{"mode": "deterministic-fallback", "content": fallback, "error": "LLM unavailable"}
		}
		if selected := probeSelection(raw, choices); selected != "" {
			content := "실행 당시 관찰 · " + facts + "\n" + label + " · " + selected + "\n추가 확인 · " + choices[selected]
			return map[string]any{"mode": "llm", "method": "guided-selection", "content": content, "duration_ms": time.Since(start).Milliseconds(), "model": loadLLM().Model, "attempts": attempt}
		}
		prompt += " 이전 선택은 유효하지 않습니다. 후보의 문장을 수정하거나 설명을 추가하지 마세요."
	}
	return map[string]any{"mode": "quality-fallback", "content": fallback, "error": "목록에 없는 진단을 제외했습니다."}
}
