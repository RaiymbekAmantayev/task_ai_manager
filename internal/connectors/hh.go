package connectors

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// hhConnector reads data through the official HeadHunter API (https://api.hh.ru/openapi/redoc).
// HH does not provide a generic change log: history is reconstructed from timestamps of negotiations and
// their messages, and the result is always marked as partial history.
type hhConnector struct {
	c        *readOnlyClient
	maxPages int
}

func newHH(cfg Config) *hhConnector {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	ua := cfg.UserAgent
	if s, ok := cfg.Settings["hh_user_agent"].(string); ok && s != "" {
		ua = s
	}
	cfg.UserAgent = ua
	return &hhConnector{c: newClient(cfg, map[string]string{"HH-User-Agent": ua}), maxPages: cfg.MaxPages}
}

func hhPath(t, id string) (string, string, bool) {
	switch strings.ToLower(t) {
	case "vacancy", "vacancies":
		return "/vacancies/" + url.PathEscape(id), "vacancy", true
	case "resume", "resumes":
		return "/resumes/" + url.PathEscape(id), "resume", true
	case "negotiation", "negotiations", "application", "response":
		return "/negotiations/" + url.PathEscape(id), "negotiation", true
	case "employer", "employers":
		return "/employers/" + url.PathEscape(id), "employer", true
	}
	return "", "", false
}

func (h *hhConnector) ObjectTypes() []string {
	return []string{"vacancy", "resume", "negotiation", "employer"}
}

func (h *hhConnector) HealthCheck(ctx context.Context) error {
	_, err := h.c.get(ctx, "/me", nil)
	return err
}

func (h *hhConnector) GetObject(ctx context.Context, req ObjectRequest) (*ExternalObject, error) {
	p, typ, ok := hhPath(req.ObjectType, req.ObjectID)
	if !ok {
		return nil, ErrUnsupported
	}
	raw, err := h.c.get(ctx, p, nil)
	obj := &ExternalObject{System: "HH", Type: typ, ID: req.ObjectID, Responses: []RawResponse{raw}}
	if err != nil {
		return obj, err
	}
	m, err := decode(raw)
	if err != nil {
		return obj, err
	}
	obj.Data = m
	obj.Name = str(m["name"])
	if obj.Name == "" {
		obj.Name = str(m["title"])
	}
	obj.CreatedAt = ParseTime(str(m["created_at"]))
	obj.UpdatedAt = ParseTime(str(m["updated_at"]))
	if typ == "negotiation" {
		if v := asMap(m["vacancy"]); v != nil && str(v["id"]) != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "vacancy", ID: str(v["id"])})
		}
		if r := asMap(m["resume"]); r != nil && str(r["id"]) != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "resume", ID: str(r["id"])})
		}
	}
	if typ == "vacancy" {
		if e := asMap(m["employer"]); e != nil && str(e["id"]) != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "employer", ID: str(e["id"])})
		}
	}
	return obj, nil
}

func (h *hhConnector) GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error) {
	base, err := h.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if err != nil {
		return nil, err
	}
	var out []ExternalObject
	for _, r := range base.Related {
		o, err := h.GetObject(ctx, ObjectRequest{ObjectType: r.Type, ObjectID: r.ID})
		if err != nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
				continue
			}
			return out, err
		}
		out = append(out, *o)
	}
	return out, nil
}

func (h *hhConnector) GetHistory(ctx context.Context, req HistoryRequest) (*EventHistory, error) {
	hist := &EventHistory{Complete: false, Notes: []string{"HH.ru не предоставляет полный журнал изменений: события восстановлены по датам создания/обновления и сообщениям."}}
	obj, err := h.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if obj != nil {
		hist.Responses = append(hist.Responses, obj.Responses...)
	}
	if err != nil {
		return hist, err
	}
	in := func(t *ExternalEvent) bool {
		ts := t.OccurredAt
		if ts == nil {
			return true
		}
		return (req.From == nil || !ts.Before(*req.From)) && (req.To == nil || !ts.After(*req.To))
	}
	add := func(ev ExternalEvent) {
		if in(&ev) {
			hist.Events = append(hist.Events, ev)
		}
	}
	if obj.CreatedAt != nil {
		add(ExternalEvent{SourceEventID: obj.Type + ":" + obj.ID + ":created", EventType: obj.Type + "_created", ObjectType: obj.Type, ObjectID: obj.ID,
			OccurredAt: obj.CreatedAt, SourceRef: "hh:" + obj.Type + ":" + obj.ID, ResponseIndex: 0})
	}
	if obj.UpdatedAt != nil && (obj.CreatedAt == nil || !obj.UpdatedAt.Equal(*obj.CreatedAt)) {
		state := asMap(obj.Data["state"])
		add(ExternalEvent{SourceEventID: obj.Type + ":" + obj.ID + ":updated:" + obj.UpdatedAt.Format("20060102T150405"), EventType: obj.Type + "_last_updated",
			ObjectType: obj.Type, ObjectID: obj.ID, OccurredAt: obj.UpdatedAt, SourceRef: "hh:" + obj.Type + ":" + obj.ID, ResponseIndex: 0,
			Data: map[string]any{"state": state, "note": "время последнего изменения; промежуточные изменения API не возвращает"}})
	}
	if obj.Type == "negotiation" {
		for page := 0; page < h.maxPages; page++ {
			q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {"50"}}
			raw, err := h.c.get(ctx, "/negotiations/"+url.PathEscape(obj.ID)+"/messages", q)
			hist.Responses = append(hist.Responses, raw)
			idx := len(hist.Responses) - 1
			if err != nil {
				if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
					hist.Notes = append(hist.Notes, "Сообщения отклика недоступны: "+err.Error())
					break
				}
				return hist, err
			}
			m, err := decode(raw)
			if err != nil {
				return hist, err
			}
			for _, it := range asSlice(m["items"]) {
				msg := asMap(it)
				author := asMap(msg["author"])
				add(ExternalEvent{SourceEventID: "message:" + str(msg["id"]), EventType: "negotiation_message", ObjectType: "negotiation", ObjectID: obj.ID,
					Actor: str(author["participant_type"]), OccurredAt: ParseTime(str(msg["created_at"])), SourceRef: "hh:message:" + str(msg["id"]), ResponseIndex: idx,
					Data: map[string]any{"state": msg["state"], "viewed_by_opponent": msg["viewed_by_opponent"]}})
			}
			pages, _ := m["pages"].(float64)
			if float64(page+1) >= pages {
				break
			}
			if page+1 == h.maxPages {
				hist.Notes = append(hist.Notes, fmt.Sprintf("Достигнут лимит страниц (%d) сообщений.", h.maxPages))
			}
		}
	}
	return hist, nil
}
