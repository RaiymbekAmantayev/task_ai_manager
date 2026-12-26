package connectors

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// Searcher is implemented by connectors that can find a person by name or phone. Read only.
type Searcher interface {
	// Search returns up to limit objects (amoCRM: deals, HolliHop: students) matching the query.
	Search(ctx context.Context, query string, limit int) ([]ExternalObject, error)
}

// Search looks the query up in contacts and deals and returns the matching deals.
func (a *amoConnector) Search(ctx context.Context, query string, limit int) ([]ExternalObject, error) {
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] && len(ids) < limit {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	find := func(coll string) ([]any, error) {
		q := url.Values{"query": {query}, "limit": {"10"}}
		if coll == "contacts" {
			q.Set("with", "leads")
		}
		raw, err := a.c.get(ctx, "/api/v4/"+coll, q)
		if err != nil || len(strings.TrimSpace(string(raw.Body))) == 0 { // 204: nothing found
			return nil, err
		}
		m, err := decode(raw)
		if err != nil {
			return nil, err
		}
		return asSlice(asMap(m["_embedded"])[coll]), nil
	}
	contacts, err := find("contacts")
	if err != nil {
		return nil, err
	}
	for _, c := range contacts {
		for _, l := range asSlice(asMap(asMap(c)["_embedded"])["leads"]) {
			add(str(asMap(l)["id"]))
		}
	}
	leads, err := find("leads")
	if err != nil {
		return nil, err
	}
	for _, l := range leads {
		add(str(asMap(l)["id"]))
	}
	out := make([]ExternalObject, 0, len(ids))
	for _, id := range ids {
		if _, err := strconv.ParseInt(id, 10, 64); err == nil {
			out = append(out, ExternalObject{System: "AMOCRM", Type: "lead", ID: id})
		}
	}
	return out, nil
}

// Search finds students by name or phone, including their parents' phones.
func (h *hollihopConnector) Search(ctx context.Context, query string, limit int) ([]ExternalObject, error) {
	_, m, err := h.call(ctx, "GetStudents", url.Values{"term": {query}, "byAgents": {"true"}, "take": {strconv.Itoa(limit)}})
	if err != nil {
		return nil, err
	}
	var out []ExternalObject
	for _, it := range asSlice(m["Students"]) {
		d := asMap(it)
		out = append(out, ExternalObject{System: "HOLLIHOP", Type: "student", ID: str(d["ClientId"]), Name: hhopName(d), Data: d})
	}
	return out, nil
}
