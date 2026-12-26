package connectors

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fakeHollihop(t *testing.T) (*hollihopConnector, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("authkey") != "secret-key" {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"Error":"Неверный ключ доступа (authkey)."}`))
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("token must not be sent as a header")
		}
		q := r.URL.Query()
		switch strings.TrimPrefix(r.URL.Path, "/Api/V2/") {
		case "GetLocations":
			_, _ = w.Write([]byte(`{"Locations":[{"Id":1,"Name":"Алматы"}]}`))
		case "GetLeads":
			if q.Get("id") == "77" {
				_, _ = w.Write([]byte(`{"Leads":[{"Id":77,"Created":"2026-12-01T09:00","Updated":"2026-12-03T10:30","FirstName":"Айгерим","LastName":"Сапарова","Status":"Пробный урок","StudentClientId":501}],"Now":"2026-12-26T10:00"}`))
				return
			}
			_, _ = w.Write([]byte(`{"Leads":[]}`))
		case "GetHistoryModifyLeadStatus":
			_, _ = w.Write([]byte(`{"Actions":[{"DateTime":"2026-12-02T12:00","LeadId":77,"BeforeId":1,"BeforeName":"Новый","AfterId":2,"AfterName":"Пробный урок"}]}`))
		case "GetStudents":
			if q.Get("clientId") == "501" {
				_, _ = w.Write([]byte(`{"Students":[{"ClientId":501,"Id":9,"Created":"2026-12-03T10:30","FirstName":"Айгерим","LastName":"Сапарова","Status":"Учится"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "GetEdUnitStudents":
			_, _ = w.Write([]byte(`{"EdUnitStudents":[{"EdUnitId":31,"EdUnitName":"English A1","StudentClientId":501,"BeginDate":"2026-12-05","Status":"Normal"}]}`))
		case "GetPayments":
			_, _ = w.Write([]byte(`{"Payments":[{"Id":900,"Created":"2026-12-04T08:00","Type":"Study","State":"Paid","Value":45000,"ValueCurrency":"KZT","PaidDate":"2026-12-04"}]}`))
		default:
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"Error":"Неверный аргумент."}`))
		}
	}))
	t.Cleanup(srv.Close)
	h := newHollihop(Config{BaseURL: srv.URL, Token: "secret-key", RatePerSec: 1000, MaxPages: 3})
	h.c.http = srv.Client()
	return h, &calls
}

func TestHollihopConnector(t *testing.T) {
	ctx := context.Background()
	h, calls := fakeHollihop(t)

	if err := h.HealthCheck(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}

	lead, err := h.GetObject(ctx, ObjectRequest{ObjectType: "lead", ObjectID: "77"})
	if err != nil {
		t.Fatalf("lead: %v", err)
	}
	if lead.Name != "Сапарова Айгерим" || lead.CreatedAt == nil || len(lead.Related) != 1 || lead.Related[0].ID != "501" {
		t.Fatalf("unexpected lead: %+v", lead)
	}
	for _, r := range lead.Responses {
		if strings.Contains(r.URL, "secret-key") {
			t.Fatalf("authkey leaked into evidence URL: %s", r.URL)
		}
	}

	if _, err := h.GetObject(ctx, ObjectRequest{ObjectType: "lead", ObjectID: "1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing lead: want ErrNotFound, got %v", err)
	}

	hist, err := h.GetHistory(ctx, HistoryRequest{ObjectType: "lead", ObjectID: "77"})
	if err != nil {
		t.Fatalf("lead history: %v", err)
	}
	var statusChange bool
	for _, e := range hist.Events {
		if e.EventType == "lead_status_changed" && e.Data["value_after"] == "Пробный урок" {
			statusChange = true
		}
	}
	if !statusChange || hist.Complete {
		t.Fatalf("lead history: %+v", hist)
	}

	shist, err := h.GetHistory(ctx, HistoryRequest{ObjectType: "student", ObjectID: "501"})
	if err != nil {
		t.Fatalf("student history: %v", err)
	}
	types := map[string]bool{}
	for _, e := range shist.Events {
		types[e.EventType] = true
	}
	for _, want := range []string{"student_created", "payment_created", "edunit_study_begin"} {
		if !types[want] {
			t.Errorf("student history lacks %s: %v", want, types)
		}
	}

	// period filter drops events outside the window
	from := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fhist, _ := h.GetHistory(ctx, HistoryRequest{ObjectType: "student", ObjectID: "501", From: &from})
	for _, e := range fhist.Events {
		if e.OccurredAt != nil && e.OccurredAt.Before(from) {
			t.Errorf("event %s at %v is before the period", e.EventType, e.OccurredAt)
		}
	}

	if _, err := h.GetObject(ctx, ObjectRequest{ObjectType: "vacancy", ObjectID: "1"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported type: %v", err)
	}
	if len(*calls) == 0 {
		t.Fatal("no calls")
	}
}

func TestHollihopBadKey(t *testing.T) {
	h, calls := fakeHollihop(t)
	h.c.token = "wrong"
	err := h.HealthCheck(context.Background())
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("a bad key must not be retried, got %d calls", len(*calls))
	}
}
