package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// hollihopConnector reads data through the Hollyhop (HolliHop) CRM API 2.0
// (https://hollipedia.t8s.ru/books/api/page/hollihop-api-20): GET https://<school>.t8s.ru/Api/V2/<Method>?authkey=...
// Only Get* methods are used. Errors come back as HTTP 500 with {"Error": "..."}.
// The API keeps a change log only for lead statuses (GetHistoryModifyLeadStatus); for other objects the
// history is reconstructed from dates of related records and is always marked as partial.
type hollihopConnector struct {
	c        *readOnlyClient
	maxPages int
}

const hhopPage = 500

func newHollihop(cfg Config) *hollihopConnector {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	c := newClient(cfg, nil)
	c.authParam = "authkey"
	c.classify = hollihopClassify
	return &hollihopConnector{c: c, maxPages: cfg.MaxPages}
}

// hollihopClassify maps {"Error": "..."} bodies to errors. The rate-limit error is retried.
func hollihopClassify(status int, body []byte) (error, bool) {
	if status < 400 {
		return nil, false
	}
	var e struct {
		Error string `json:"Error"`
	}
	if json.Unmarshal(body, &e) != nil || e.Error == "" {
		return nil, false // not a Hollyhop error body: default handling
	}
	low := strings.ToLower(e.Error)
	switch {
	case strings.Contains(low, "limit is exceeded"):
		return ErrRateLimited, true
	case strings.Contains(low, "authkey") || strings.Contains(low, "ключ") || strings.Contains(low, "доступ") || strings.Contains(low, "access"):
		return fmt.Errorf("%w (Hollyhop: %s)", ErrUnauthorized, e.Error), false
	}
	return fmt.Errorf("Hollyhop: %s", e.Error), false
}

// hhopKind describes one object type: the API method, the response key and the filter for a single object.
type hhopKind struct {
	typ, method, key, idParam string
	paged                     bool
}

func hollihopKind(t string) (hhopKind, bool) {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "student", "students", "client", "clients":
		return hhopKind{"student", "GetStudents", "Students", "clientId", true}, true
	case "lead", "leads":
		return hhopKind{"lead", "GetLeads", "Leads", "id", true}, true
	case "payment", "payments":
		return hhopKind{"payment", "GetPayments", "Payments", "id", true}, true
	case "edunit", "edunits", "group", "groups":
		return hhopKind{"edunit", "GetEdUnits", "EdUnits", "id", false}, true
	case "study_request", "studyrequest", "request", "requests":
		return hhopKind{"study_request", "GetStudyRequests", "StudyRequests", "id", true}, true
	case "company", "companies":
		return hhopKind{"company", "GetCompanies", "Companies", "clientId", true}, true
	}
	return hhopKind{}, false
}

func (h *hollihopConnector) ObjectTypes() []string {
	return []string{"student", "lead", "payment", "edunit", "study_request", "company"}
}

func (h *hollihopConnector) HealthCheck(ctx context.Context) error {
	raw, err := h.c.get(ctx, "/Api/V2/GetLocations", nil)
	if err != nil {
		return err
	}
	m, err := decode(raw)
	if err != nil {
		return err
	}
	if _, ok := m["Locations"]; !ok && len(m) > 0 {
		return fmt.Errorf("unexpected Hollyhop response")
	}
	return nil
}

func (h *hollihopConnector) call(ctx context.Context, method string, q url.Values) (RawResponse, map[string]any, error) {
	raw, err := h.c.get(ctx, "/Api/V2/"+method, q)
	if err != nil {
		return raw, nil, err
	}
	m, err := decode(raw)
	return raw, m, err
}

func (h *hollihopConnector) GetObject(ctx context.Context, req ObjectRequest) (*ExternalObject, error) {
	k, ok := hollihopKind(req.ObjectType)
	if !ok {
		return nil, ErrUnsupported
	}
	if _, err := strconv.ParseInt(req.ObjectID, 10, 64); err != nil {
		return nil, fmt.Errorf("Hollyhop object id must be numeric")
	}
	obj := &ExternalObject{System: "HOLLIHOP", Type: k.typ, ID: req.ObjectID}
	q := url.Values{k.idParam: {req.ObjectID}}
	if k.paged {
		q.Set("take", "1")
	}
	raw, m, err := h.call(ctx, k.method, q)
	obj.Responses = append(obj.Responses, raw)
	if err != nil {
		return obj, err
	}
	items := asSlice(m[k.key])
	// A student/company id may be given as the student Id instead of the ClientId: try that too.
	if len(items) == 0 && k.idParam == "clientId" {
		raw, m, err = h.call(ctx, k.method, url.Values{"id": {req.ObjectID}, "take": {"1"}})
		obj.Responses = append(obj.Responses, raw)
		if err != nil {
			return obj, err
		}
		items = asSlice(m[k.key])
	}
	if len(items) == 0 {
		return obj, ErrNotFound
	}
	d := asMap(items[0])
	obj.Data = d
	obj.Name = hhopName(d)
	obj.CreatedAt = ParseTime(str(d["Created"]))
	obj.UpdatedAt = ParseTime(str(d["Updated"]))
	if k.idParam == "clientId" && str(d["ClientId"]) != "" {
		obj.ID = str(d["ClientId"]) // canonical id for students and companies
	}
	switch k.typ {
	case "lead":
		if id := str(d["StudentClientId"]); id != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "student", ID: id})
		}
	case "payment":
		if id := str(d["ClientId"]); id != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "student", ID: id})
		}
	case "study_request":
		if id := str(d["LeadId"]); id != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "lead", ID: id})
		}
		if id := str(d["StudentClientId"]); id != "" {
			obj.Related = append(obj.Related, ObjectRef{Type: "student", ID: id})
		}
	case "student":
		// groups the student is enrolled in
		raw, m, err := h.call(ctx, "GetEdUnitStudents", url.Values{"studentClientId": {obj.ID}, "take": {"50"}})
		obj.Responses = append(obj.Responses, raw)
		if err == nil {
			seen := map[string]bool{}
			for _, it := range asSlice(m["EdUnitStudents"]) {
				if id := str(asMap(it)["EdUnitId"]); id != "" && !seen[id] {
					seen[id] = true
					obj.Related = append(obj.Related, ObjectRef{Type: "edunit", ID: id})
				}
			}
		}
	}
	return obj, nil
}

func hhopName(d map[string]any) string {
	if n := str(d["Name"]); n != "" {
		return n
	}
	parts := []string{}
	for _, k := range []string{"LastName", "FirstName", "MiddleName"} {
		if v := str(d[k]); v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	return str(d["ClientName"])
}

func (h *hollihopConnector) GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error) {
	base, err := h.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if err != nil {
		return nil, err
	}
	var out []ExternalObject
	for i, r := range base.Related {
		if i >= 20 {
			break
		}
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

// hhopTime formats a filter time the way the API expects (UTC, YYYY-MM-DDThh:mm).
func hhopTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04") }

func (h *hollihopConnector) GetHistory(ctx context.Context, req HistoryRequest) (*EventHistory, error) {
	k, ok := hollihopKind(req.ObjectType)
	if !ok {
		return nil, ErrUnsupported
	}
	hist := &EventHistory{Complete: false}
	obj, err := h.GetObject(ctx, ObjectRequest{ObjectType: req.ObjectType, ObjectID: req.ObjectID})
	if obj != nil {
		hist.Responses = append(hist.Responses, obj.Responses...)
	}
	if err != nil {
		return hist, err
	}
	in := func(ts *time.Time) bool {
		return ts == nil || (req.From == nil || !ts.Before(*req.From)) && (req.To == nil || !ts.After(*req.To))
	}
	add := func(ev ExternalEvent) {
		if in(ev.OccurredAt) {
			hist.Events = append(hist.Events, ev)
		}
	}
	ref := "hollihop:" + k.typ + ":" + obj.ID
	if obj.CreatedAt != nil {
		add(ExternalEvent{SourceEventID: k.typ + ":" + obj.ID + ":created", EventType: k.typ + "_created", ObjectType: k.typ, ObjectID: obj.ID,
			OccurredAt: obj.CreatedAt, SourceRef: ref, Data: map[string]any{"status": obj.Data["Status"]}})
	}
	if obj.UpdatedAt != nil && (obj.CreatedAt == nil || !obj.UpdatedAt.Equal(*obj.CreatedAt)) {
		add(ExternalEvent{SourceEventID: k.typ + ":" + obj.ID + ":updated:" + obj.UpdatedAt.Format("20060102T1504"), EventType: k.typ + "_last_updated",
			ObjectType: k.typ, ObjectID: obj.ID, OccurredAt: obj.UpdatedAt, SourceRef: ref,
			Data: map[string]any{"status": obj.Data["Status"], "note": "время последнего изменения статуса, контактов или ответственных; промежуточные изменения API не возвращает"}})
	}

	switch k.typ {
	case "lead":
		hist.Notes = append(hist.Notes, "Hollyhop хранит журнал только для смены статусов лида (GetHistoryModifyLeadStatus); остальные изменения восстановлены по датам.")
		q := url.Values{"leadId": {obj.ID}}
		if req.From != nil {
			q.Set("dateTimeFrom", hhopTime(*req.From))
		}
		if req.To != nil {
			q.Set("dateTimeTo", hhopTime(*req.To))
		}
		if err := h.paginate(ctx, "GetHistoryModifyLeadStatus", "Actions", q, hist, func(a map[string]any, idx int) {
			at := ParseTime(str(a["DateTime"]))
			add(ExternalEvent{SourceEventID: "lead_status:" + obj.ID + ":" + str(a["DateTime"]) + ":" + str(a["AfterId"]), EventType: "lead_status_changed",
				ObjectType: "lead", ObjectID: obj.ID, OccurredAt: at, SourceRef: ref, ResponseIndex: idx,
				Data: map[string]any{"value_before": a["BeforeName"], "value_after": a["AfterName"], "before_id": a["BeforeId"], "after_id": a["AfterId"]}})
		}); err != nil {
			return hist, err
		}
	case "student":
		hist.Notes = append(hist.Notes, "Hollyhop не отдаёт журнал изменений ученика: события восстановлены по датам платежей и зачислений в группы.")
		q := url.Values{"clientId": {obj.ID}}
		if req.From != nil {
			q.Set("createdFrom", hhopTime(*req.From))
		}
		if req.To != nil {
			q.Set("createdTo", hhopTime(*req.To))
		}
		if err := h.paginate(ctx, "GetPayments", "Payments", q, hist, func(p map[string]any, idx int) {
			add(ExternalEvent{SourceEventID: "payment:" + str(p["Id"]) + ":created", EventType: "payment_created", ObjectType: "payment", ObjectID: str(p["Id"]),
				OccurredAt: ParseTime(str(p["Created"])), SourceRef: "hollihop:payment:" + str(p["Id"]), ResponseIndex: idx,
				Data: map[string]any{"student_client_id": obj.ID, "type": p["Type"], "state": p["State"], "value": p["Value"], "currency": p["ValueCurrency"],
					"date": p["Date"], "paid_date": p["PaidDate"], "required_paid_date": p["RequiredPaidDate"], "method": p["PaymentMethodName"]}})
		}); err != nil {
			return hist, err
		}
		if err := h.paginate(ctx, "GetEdUnitStudents", "EdUnitStudents", url.Values{"studentClientId": {obj.ID}}, hist, func(e map[string]any, idx int) {
			data := map[string]any{"edunit_id": e["EdUnitId"], "edunit_name": e["EdUnitName"], "status": e["Status"]}
			if b := ParseTime(str(e["BeginDate"])); b != nil {
				add(ExternalEvent{SourceEventID: "enrolment:" + str(e["EdUnitId"]) + ":" + obj.ID + ":begin", EventType: "edunit_study_begin", ObjectType: "student",
					ObjectID: obj.ID, OccurredAt: b, SourceRef: "hollihop:edunit:" + str(e["EdUnitId"]), ResponseIndex: idx, Data: data})
			}
			if en := ParseTime(str(e["EndDate"])); en != nil {
				add(ExternalEvent{SourceEventID: "enrolment:" + str(e["EdUnitId"]) + ":" + obj.ID + ":end", EventType: "edunit_study_end", ObjectType: "student",
					ObjectID: obj.ID, OccurredAt: en, SourceRef: "hollihop:edunit:" + str(e["EdUnitId"]), ResponseIndex: idx, Data: data})
			}
		}); err != nil {
			return hist, err
		}
	case "payment":
		hist.Notes = append(hist.Notes, "Для платежа доступны только даты создания, оплаты и требуемой оплаты.")
		if p := ParseTime(str(obj.Data["PaidDate"])); p != nil {
			add(ExternalEvent{SourceEventID: "payment:" + obj.ID + ":paid", EventType: "payment_paid", ObjectType: "payment", ObjectID: obj.ID, OccurredAt: p,
				SourceRef: ref, Data: map[string]any{"state": obj.Data["State"], "value": obj.Data["Value"]}})
		}
	default:
		hist.Notes = append(hist.Notes, "Hollyhop не отдаёт журнал изменений для этого типа объекта: доступны только даты создания и последнего изменения.")
	}
	return hist, nil
}

// paginate walks skip/take pages of a list method.
func (h *hollihopConnector) paginate(ctx context.Context, method, key string, q url.Values, hist *EventHistory, each func(map[string]any, int)) error {
	for page := 0; page < h.maxPages; page++ {
		q.Set("take", strconv.Itoa(hhopPage))
		q.Set("skip", strconv.Itoa(page*hhopPage))
		raw, m, err := h.call(ctx, method, q)
		hist.Responses = append(hist.Responses, raw)
		idx := len(hist.Responses) - 1
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				hist.Notes = append(hist.Notes, method+": нет доступа.")
				return nil
			}
			return err
		}
		items := asSlice(m[key])
		for _, it := range items {
			if mm := asMap(it); mm != nil {
				each(mm, idx)
			}
		}
		if len(items) < hhopPage {
			return nil
		}
		if page+1 == h.maxPages {
			hist.Notes = append(hist.Notes, fmt.Sprintf("Достигнут лимит страниц (%d) для %s: данные могут быть неполными.", h.maxPages, method))
		}
	}
	return nil
}
