package connectors

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// amoConnector reads data through the official amoCRM REST API v4 (https://www.amocrm.ru/developers/content/crm_platform/api-reference).
// The events endpoint exposes only the history the account plan and token scopes allow — the result is marked incomplete
// whenever that cannot be guaranteed (spec §14.4: do not assume full history).
type amoConnector struct {
	c        *readOnlyClient
	maxPages int
}

func newAmo(cfg Config) *amoConnector {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &amoConnector{c: newClient(cfg, nil), maxPages: cfg.MaxPages}
}

// entity maps user-facing object types to amoCRM API entities.
func amoEntity(t string) (collection, eventEntity string, ok bool) {
	switch strings.ToLower(t) {
	case "lead", "leads", "deal", "deals":
		return "leads", "lead", true
	case "contact", "contacts":
		return "contacts", "contact", true
	case "company", "companies":
		return "companies", "company", true
	}
	return "", "", false
}

func (a *amoConnector) ObjectTypes() []string { return []string{"lead", "contact", "company"} }

func (a *amoConnector) HealthCheck(ctx context.Context) error {
	_, err := a.c.get(ctx, "/api/v4/account", nil)
	return err
}

func (a *amoConnector) GetObject(ctx context.Context, req ObjectRequest) (*ExternalObject, error) {
	coll, _, ok := amoEntity(req.ObjectType)
	if !ok {
		return nil, ErrUnsupported
	}
	if _, err := strconv.ParseInt(req.ObjectID, 10, 64); err != nil {
		return nil, fmt.Errorf("amoCRM object id must be numeric")
	}
	q := url.Values{}
	if coll == "leads" {
		q.Set("with", "contacts,companies,catalog_elements")
	} else {
		q.Set("with", "leads")
	}
	raw, err := a.c.get(ctx, "/api/v4/"+coll+"/"+req.ObjectID, q)
	obj := &ExternalObject{System: "AMOCRM", Type: strings.TrimSuffix(coll, "s"), ID: req.ObjectID, Responses: []RawResponse{raw}}
	if coll == "companies" {
		obj.Type = "company"
	}
	if err != nil {
		return obj, err
	}
	m, err := decode(raw)
	if err != nil {
		return obj, err
	}
	obj.Data = m
	obj.Name = str(m["name"])
	obj.CreatedAt = unixPtr(m["created_at"])
	obj.UpdatedAt = unixPtr(m["updated_at"])
	if emb := asMap(m["_embedded"]); emb != nil {
		for _, rel := range []struct{ key, typ string }{{"contacts", "contact"}, {"companies", "company"}, {"leads", "lead"}} {
			for _, it := range asSlice(emb[rel.key]) {
				if id := str(asMap(it)["id"]); id != "" {
					obj.Related = append(obj.Related, ObjectRef{Type: rel.typ, ID: id})
				}
			}
		}
	}
	return obj, nil
}

func (a *amoConnector) GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error) {
	base, err := a.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if err != nil {
		return nil, err
	}
	var out []ExternalObject
	for _, r := range base.Related {
		o, err := a.GetObject(ctx, ObjectRequest{ObjectType: r.Type, ObjectID: r.ID})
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

func (a *amoConnector) GetHistory(ctx context.Context, req HistoryRequest) (*EventHistory, error) {
	coll, ent, ok := amoEntity(req.ObjectType)
	if !ok {
		return nil, ErrUnsupported
	}
	h := &EventHistory{Complete: true}
	h.Notes = append(h.Notes, "amoCRM: история ограничена тем, что отдаёт /api/v4/events для текущего тарифа и прав токена; полнота не гарантируется.")
	// events
	q := url.Values{}
	q.Set("filter[entity][]", ent)
	q.Set("filter[entity_id][]", req.ObjectID)
	q.Set("limit", "100")
	if req.From != nil {
		q.Set("filter[created_at][from]", strconv.FormatInt(req.From.Unix(), 10))
	}
	if req.To != nil {
		q.Set("filter[created_at][to]", strconv.FormatInt(req.To.Unix(), 10))
	}
	if err := a.paginate(ctx, "/api/v4/events", q, h, "events", func(item map[string]any, idx int) {
		ev := ExternalEvent{SourceEventID: str(item["id"]), EventType: str(item["type"]), ObjectType: str(item["entity_type"]), ObjectID: str(item["entity_id"]),
			Actor: str(item["created_by"]), OccurredAt: unixPtr(item["created_at"]), SourceRef: "amocrm:event:" + str(item["id"]), ResponseIndex: idx,
			Data: map[string]any{"value_before": item["value_before"], "value_after": item["value_after"]}}
		h.Events = append(h.Events, ev)
	}); err != nil {
		if errors.Is(err, ErrForbidden) {
			h.Complete = false
			h.Notes = append(h.Notes, "Нет доступа к событиям (/api/v4/events): токену не хватает прав.")
		} else {
			return h, err
		}
	}
	// notes
	nq := url.Values{}
	nq.Set("limit", "100")
	if err := a.paginate(ctx, "/api/v4/"+coll+"/"+req.ObjectID+"/notes", nq, h, "notes", func(item map[string]any, idx int) {
		created := unixPtr(item["created_at"])
		if req.From != nil && created != nil && created.Before(*req.From) || req.To != nil && created != nil && created.After(*req.To) {
			return
		}
		h.Events = append(h.Events, ExternalEvent{SourceEventID: "note:" + str(item["id"]), EventType: "note_" + str(item["note_type"]), ObjectType: ent,
			ObjectID: req.ObjectID, Actor: str(item["created_by"]), OccurredAt: created, SourceRef: "amocrm:note:" + str(item["id"]), ResponseIndex: idx,
			Data: map[string]any{"params": item["params"]}})
	}); err != nil && !errors.Is(err, ErrNotFound) {
		if errors.Is(err, ErrForbidden) {
			h.Complete = false
			h.Notes = append(h.Notes, "Нет доступа к примечаниям объекта.")
		} else {
			return h, err
		}
	}
	return h, nil
}

func (a *amoConnector) paginate(ctx context.Context, path string, q url.Values, h *EventHistory, key string, each func(map[string]any, int)) error {
	for page := 1; page <= a.maxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		raw, err := a.c.get(ctx, path, q)
		h.Responses = append(h.Responses, raw)
		idx := len(h.Responses) - 1
		if err != nil {
			return err
		}
		if raw.Status == 204 {
			return nil
		}
		m, err := decode(raw)
		if err != nil {
			return err
		}
		items := asSlice(asMap(m["_embedded"])[key])
		for _, it := range items {
			if mm := asMap(it); mm != nil {
				each(mm, idx)
			}
		}
		if asMap(asMap(m["_links"])["next"]) == nil || len(items) == 0 {
			return nil
		}
		if page == a.maxPages {
			h.Complete = false
			h.Notes = append(h.Notes, fmt.Sprintf("Достигнут лимит страниц (%d) для %s: данные могут быть неполными.", a.maxPages, path))
		}
	}
	return nil
}
