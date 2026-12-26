package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
)

// MockProvider returns deterministic, clearly-labelled test responses (spec §20.2).
// Results are marked is_test and never presented as real AI analysis.
// Test hooks: a prompt containing "[[mock:fail]]" fails with a retryable server error,
// "[[mock:unresolved]]" makes investigation operations report resolved=false (escalation).
type MockProvider struct {
	Calls atomic.Int64
}

func NewMock() *MockProvider { return &MockProvider{} }

func (m *MockProvider) Code() string { return "MOCK" }

func (m *MockProvider) Complete(ctx context.Context, req Request) (*Response, error) {
	m.Calls.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.Contains(req.Prompt, "[[mock:fail]]") {
		return nil, &ProviderError{Class: ErrServer, Status: 500, Retryable: true, Message: "mock provider failure"}
	}
	unresolved := strings.Contains(req.Prompt, "[[mock:unresolved]]") && !strings.Contains(req.Model, "complex")
	var out any
	note := "MOCK: тестовый ответ, не является реальным анализом AI"
	switch req.Operation {
	case "TASK_CLASSIFICATION":
		out = map[string]any{"type": "BUG", "priority": "MEDIUM", "complexity": "MEDIUM", "summary": note,
			"missing_information": []string{"Шаги воспроизведения"}, "confidence": 0.5}
	case "REQUIREMENT_EXTRACTION":
		out = map[string]any{"requirements": []map[string]any{{"kind": "FUNCTIONAL", "text": note, "source_quote": ""}},
			"open_questions": []string{"Какой ожидаемый результат?"}, "confidence": 0.5}
	case "CLARIFICATION_GENERATION":
		out = map[string]any{"questions": []map[string]any{{"question": "Какой ожидаемый результат?", "why": note}}}
	case "SPEC_DRAFT":
		out = map[string]any{"sections": map[string]string{"goal": "MOCK: цель (тестовый черновик)", "scope": "MOCK: границы (тестовый черновик)"},
			"assumptions": []string{note}, "open_questions": []string{}}
	case "SPEC_REVIEW":
		out = map[string]any{"issues": []map[string]any{{"section": "acceptance_criteria", "severity": "LOW", "problem": note, "suggestion": ""}},
			"ready_for_customer": false}
	case "INCIDENT_TIMELINE_EXPLANATION":
		out = map[string]any{"explanation": note, "key_events": []any{}, "gaps": []string{}}
	case "ROOT_CAUSE_INVESTIGATION", "LARGE_INTEGRATION_INVESTIGATION":
		out = map[string]any{"resolved": !unresolved,
			"hypotheses": []map[string]any{{"statement": "MOCK: гипотеза для проверки человеком", "is_root_cause_candidate": true,
				"supporting_event_ids": []string{}, "confidence": 0.3}},
			"missing_evidence": []string{}, "next_steps": []string{"Проверить логи backend"},
			"unresolved_reason": map[bool]string{true: "MOCK: недостаточно данных", false: ""}[unresolved]}
	case "CUSTOMER_SUPPORT":
		human := strings.Contains(req.Prompt, "[[mock:human]]")
		out = map[string]any{"answer": "MOCK: тестовый ответ поддержки, не является реальным ответом AI", "needs_human": human,
			"services": []string{}, "confidence": 0.5}
	case "MESSAGE_INTAKE":
		intent, key := "TASK", ""
		if strings.Contains(req.Prompt, "[[mock:investigate]]") {
			intent = "INVESTIGATE"
		}
		if strings.Contains(req.Prompt, "[[mock:question]]") {
			intent = "QUESTION"
		}
		if _, rest, ok := strings.Cut(req.Prompt, "key="); ok {
			key, _, _ = strings.Cut(rest, " ")
		}
		out = map[string]any{"intent": intent, "project_key": key, "type": "FEATURE", "priority": "P2", "title": "MOCK: задача из сообщения",
			"system": "MOCK: система", "person": "", "knowledge": []string{"несуществующая запись"}, "files": []string{}, "questions": []string{}}
		if strings.Contains(req.Prompt, "[[mock:unclear]]") && !strings.Contains(req.Prompt, "Ответ: ") {
			out.(map[string]any)["questions"] = []string{"MOCK: в какой воронке?"}
		}
	case "MESSAGE_INVESTIGATION":
		answer := "MOCK: причина найдена в истории сделки"
		if strings.Contains(req.Prompt, "учеников HolliHop: 0") {
			answer = "MOCK: в HolliHop не найден"
		}
		out = map[string]any{"answer": answer, "cause_found": true}
	case "MESSAGE_IMAGE":
		out = map[string]any{"description": fmt.Sprintf("MOCK: на снимках (%d) ошибка сохранения отметки", len(req.Images))}
	case "MESSAGE_PLAN":
		questions := []string{}
		if strings.Contains(req.Prompt, "[[mock:unclear]]") && !strings.Contains(req.Prompt, "Ответ: ") {
			questions = []string{"MOCK: в какой воронке?"}
		}
		out = map[string]any{"questions": questions, "warnings": []string{"MOCK: поле обязательно только по этапу"},
			"do": []string{"MOCK: сделать"}, "dont": []string{"MOCK: не трогать"}, "cases": []string{}, "acceptance": []string{}}
	case "SERVICE_STUDY":
		out = map[string]any{"overview": "MOCK: тестовый обзор сервиса", "faq": []map[string]any{{"q": "MOCK: вопрос", "a": "MOCK: ответ"}},
			"gaps": []string{"MOCK: не указаны цены"}}
	default:
		out = map[string]any{"summary": note, "affected_areas": []any{}, "risks": []string{}, "recommendations": []string{}, "confidence": 0.5}
	}
	b, _ := json.Marshal(out)
	text := string(b)
	return &Response{
		Text:       text,
		Usage:      Usage{InputTokens: EstimateTokens(req.System + req.Prompt), OutputTokens: len(text)/4 + 1},
		ResponseID: "mock-" + req.Operation,
		StopReason: "end_turn",
		Model:      req.Model,
	}, nil
}
