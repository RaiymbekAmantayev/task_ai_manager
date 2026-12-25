package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MockConnector returns a deterministic dataset for tests and demos (no network). Object "deal" 1001 simulates a
// webhook-driven status change whose backend processing failed; any other id is NotFound.
type MockConnector struct {
	Base time.Time
}

func NewMock() *MockConnector {
	return &MockConnector{Base: time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)}
}

func (m *MockConnector) ObjectTypes() []string { return []string{"deal", "contact"} }

func (m *MockConnector) HealthCheck(context.Context) error { return nil }

func (m *MockConnector) resp(path string, body any) RawResponse {
	b, _ := json.Marshal(body)
	return RawResponse{Method: "GET", URL: "mock://external" + path, Status: 200, ContentType: "application/json", Body: b, FetchedAt: m.Base.Add(2 * time.Hour)}
}

func (m *MockConnector) GetObject(_ context.Context, req ObjectRequest) (*ExternalObject, error) {
	t := strings.ToLower(req.ObjectType)
	switch {
	case t == "deal" && req.ObjectID == "1001":
		data := map[string]any{"id": 1001, "name": "Сделка ООО Ромашка", "status": "Оплата", "pipeline": "Продажи", "responsible_user_id": 42,
			"created_at": m.Base.Unix(), "updated_at": m.Base.Add(30 * time.Minute).Unix(), "contact_id": 501}
		r := m.resp("/deals/1001", data)
		c, u := m.Base, m.Base.Add(30*time.Minute)
		return &ExternalObject{System: "MOCK", Type: "deal", ID: "1001", Name: "Сделка ООО Ромашка", Data: data, CreatedAt: &c, UpdatedAt: &u,
			Responses: []RawResponse{r}, Related: []ObjectRef{{Type: "contact", ID: "501"}}}, nil
	case t == "contact" && req.ObjectID == "501":
		data := map[string]any{"id": 501, "name": "Иван Петров", "phone": "+7 700 000 00 00"}
		return &ExternalObject{System: "MOCK", Type: "contact", ID: "501", Name: "Иван Петров", Data: data, Responses: []RawResponse{m.resp("/contacts/501", data)}}, nil
	case t != "deal" && t != "contact":
		return nil, ErrUnsupported
	}
	return &ExternalObject{System: "MOCK", Type: t, ID: req.ObjectID, Responses: []RawResponse{{Method: "GET", URL: fmt.Sprintf("mock://external/%ss/%s", t, req.ObjectID), Status: 404, Body: []byte(`{"error":"not found"}`)}}}, ErrNotFound
}

func (m *MockConnector) GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error) {
	base, err := m.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if err != nil {
		return nil, err
	}
	var out []ExternalObject
	for _, r := range base.Related {
		if o, err := m.GetObject(ctx, ObjectRequest{ObjectType: r.Type, ObjectID: r.ID}); err == nil {
			out = append(out, *o)
		}
	}
	return out, nil
}

func (m *MockConnector) GetHistory(_ context.Context, req HistoryRequest) (*EventHistory, error) {
	if strings.ToLower(req.ObjectType) != "deal" || req.ObjectID != "1001" {
		return nil, ErrNotFound
	}
	b := m.Base
	events := []map[string]any{
		{"id": "ev-1", "type": "deal_created", "at": b, "actor": "user:42"},
		{"id": "ev-2", "type": "status_changed", "at": b.Add(30 * time.Minute), "actor": "user:42", "from": "Переговоры", "to": "Оплата",
			"webhook_id": "wh-777", "webhook_sent_at": b.Add(30*time.Minute + 2*time.Second)},
	}
	body := map[string]any{"_embedded": map[string]any{"events": events}}
	h := &EventHistory{Complete: true, Responses: []RawResponse{m.resp("/deals/1001/events", body)}, Notes: []string{"Mock: детерминированные тестовые данные."}}
	for _, e := range events {
		at := e["at"].(time.Time)
		ev := ExternalEvent{SourceEventID: e["id"].(string), EventType: e["type"].(string), ObjectType: "deal", ObjectID: "1001", Actor: e["actor"].(string),
			OccurredAt: &at, SourceRef: "mock:event:" + e["id"].(string), Data: map[string]any{}}
		if w, ok := e["webhook_id"].(string); ok {
			ev.WebhookID = w
			s := e["webhook_sent_at"].(time.Time)
			ev.SentAt = &s
			ev.Data["from"], ev.Data["to"] = e["from"], e["to"]
		}
		if (req.From == nil || !at.Before(*req.From)) && (req.To == nil || !at.After(*req.To)) {
			h.Events = append(h.Events, ev)
		}
	}
	return h, nil
}
