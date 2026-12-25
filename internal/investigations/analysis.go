package investigations

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Event struct {
	ID            uuid.UUID       `db:"id" json:"id"`
	System        string          `db:"external_system_code" json:"system"`
	SourceEventID *string         `db:"source_event_id" json:"source_event_id"`
	EventType     string          `db:"event_type" json:"event_type"`
	ObjectType    *string         `db:"object_type" json:"object_type"`
	ObjectID      *string         `db:"object_id" json:"object_id"`
	Actor         *string         `db:"actor" json:"actor"`
	OccurredAt    *time.Time      `db:"occurred_at" json:"occurred_at"`
	SentAt        *time.Time      `db:"sent_at" json:"sent_at"`
	ReceivedAt    *time.Time      `db:"received_at" json:"received_at"`
	ProcessedAt   *time.Time      `db:"processed_at" json:"processed_at"`
	SortAt        time.Time       `db:"sort_at" json:"sort_at"`
	SortBasis     string          `db:"sort_basis" json:"sort_basis"`
	RequestID     *string         `db:"request_id" json:"request_id"`
	CorrelationID *string         `db:"correlation_id" json:"correlation_id"`
	WebhookID     *string         `db:"webhook_id" json:"webhook_id"`
	SourceRef     string          `db:"source_reference" json:"source_reference"`
	EvidenceID    uuid.UUID       `db:"evidence_id" json:"evidence_id"`
	Data          json.RawMessage `db:"normalized_data" json:"data"`
	LocalTime     string          `db:"-" json:"local_time"`
	Links         []Link          `db:"-" json:"links,omitempty"`
}

type Link struct {
	ID          uuid.UUID `db:"id" json:"id"`
	EventA      uuid.UUID `db:"event_a_id" json:"event_a_id"`
	EventB      uuid.UUID `db:"event_b_id" json:"event_b_id"`
	MatchType   string    `db:"match_type" json:"match_type"`
	MatchValue  *string   `db:"match_value" json:"match_value"`
	Certainty   string    `db:"certainty" json:"certainty"`
	TimeDeltaMs *int64    `db:"time_delta_ms" json:"time_delta_ms"`
	CreatedBy   string    `db:"created_by_kind" json:"created_by_kind"`
}

const eventCols = `id, external_system_code, source_event_id, event_type, object_type, object_id, actor, occurred_at, sent_at, received_at, processed_at,
	sort_at, sort_basis, request_id, correlation_id, webhook_id, source_reference, evidence_id, normalized_data`

func (s *Service) events(ctx context.Context, invID uuid.UUID) ([]Event, error) {
	return database.CollectRows[Event](s.db.Q(ctx).Query(ctx, `SELECT `+eventCols+` FROM investigation_events WHERE investigation_id=$1 ORDER BY sort_at, id`, invID))
}

type TimelineFilter struct {
	System    string
	EventType string
	Query     string
	From      *time.Time
	To        *time.Time
	Timezone  string
}

// Timeline returns events sorted by time with correlation links; times are UTC plus a local rendering.
func (s *Service) Timeline(ctx context.Context, id uuid.UUID, f TimelineFilter) ([]Event, []Link, error) {
	inv, err := s.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	tz := f.Timezone
	if tz == "" && inv.Timezone != nil {
		tz = *inv.Timezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	all, err := s.events(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	links, err := database.CollectRows[Link](s.db.Q(ctx).Query(ctx, `SELECT id, event_a_id, event_b_id, match_type, match_value, certainty, time_delta_ms, created_by_kind
		FROM investigation_event_links WHERE investigation_id=$1`, id))
	if err != nil {
		return nil, nil, err
	}
	byEvent := map[uuid.UUID][]Link{}
	for _, l := range links {
		byEvent[l.EventA] = append(byEvent[l.EventA], l)
		byEvent[l.EventB] = append(byEvent[l.EventB], l)
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	out := make([]Event, 0, len(all))
	for _, e := range all {
		if f.System != "" && !strings.EqualFold(e.System, f.System) {
			continue
		}
		if f.EventType != "" && !strings.EqualFold(e.EventType, f.EventType) {
			continue
		}
		if f.From != nil && e.SortAt.Before(*f.From) || f.To != nil && e.SortAt.After(*f.To) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.EventType+" "+string(e.Data)+" "+deref(e.ObjectID)+" "+deref(e.RequestID)), q) {
			continue
		}
		e.LocalTime = e.SortAt.In(loc).Format("2006-01-02 15:04:05.000 MST")
		e.Links = byEvent[e.ID]
		out = append(out, e)
	}
	return out, links, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

const proximityWindow = 10 * time.Second

// Correlate rebuilds system-generated links: exact matches by IDs (EXACT) and time proximity across systems
// (always HYPOTHESIS, spec §14.9). User/AI links are kept.
func (s *Service) Correlate(ctx context.Context, id uuid.UUID) error {
	evs, err := s.events(ctx, id)
	if err != nil {
		return err
	}
	type key struct{ kind, value string }
	groups := map[key][]Event{}
	add := func(kind, value string, e Event) {
		if v := strings.TrimSpace(value); v != "" {
			groups[key{kind, v}] = append(groups[key{kind, v}], e)
		}
	}
	for _, e := range evs {
		add("REQUEST_ID", deref(e.RequestID), e)
		add("CORRELATION_ID", deref(e.CorrelationID), e)
		add("WEBHOOK_ID", deref(e.WebhookID), e)
		if e.ObjectID != nil {
			add("EXTERNAL_OBJECT_ID", deref(e.ObjectID), e)
		}
		var data map[string]any
		_ = json.Unmarshal(e.Data, &data)
		for _, k := range []string{"event_id", "source_event_id", "external_event_id"} {
			if v, ok := data[k]; ok {
				add("EVENT_ID", fmt.Sprint(v), e)
			}
		}
		if e.SourceEventID != nil {
			add("EVENT_ID", *e.SourceEventID, e)
		}
		for _, k := range []string{"internal_id", "internal_object_id"} {
			if v, ok := data[k]; ok {
				add("INTERNAL_OBJECT_ID", fmt.Sprint(v), e)
			}
		}
	}
	type pair struct{ a, b uuid.UUID }
	exact := map[pair]bool{}
	type linkRow struct {
		a, b      uuid.UUID
		matchType string
		value     *string
		certainty string
		delta     int64
	}
	var rows []linkRow
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].kind+keys[i].value < keys[j].kind+keys[j].value })
	for _, k := range keys {
		g := groups[k]
		if len(g) < 2 || len(g) > 200 {
			continue
		}
		if k.kind == "EXTERNAL_OBJECT_ID" {
			// the same object id only links events across different systems (inside one system it is trivially shared)
			systems := map[string]bool{}
			for _, e := range g {
				systems[e.System] = true
			}
			if len(systems) < 2 {
				continue
			}
		}
		if k.kind == "EVENT_ID" {
			systems := map[string]bool{}
			for _, e := range g {
				systems[e.System] = true
			}
			if len(systems) < 2 {
				continue
			}
		}
		sort.Slice(g, func(i, j int) bool { return g[i].SortAt.Before(g[j].SortAt) })
		for i := 1; i < len(g); i++ {
			a, b := g[i-1], g[i]
			if a.ID == b.ID {
				continue
			}
			if k.kind == "EXTERNAL_OBJECT_ID" && a.System == b.System {
				continue
			}
			v := k.value
			rows = append(rows, linkRow{a.ID, b.ID, k.kind, &v, "EXACT", b.SortAt.Sub(a.SortAt).Milliseconds()})
			exact[pair{a.ID, b.ID}], exact[pair{b.ID, a.ID}] = true, true
		}
	}
	// time proximity across systems
	for i := 0; i < len(evs); i++ {
		for j := i + 1; j < len(evs) && evs[j].SortAt.Sub(evs[i].SortAt) <= proximityWindow; j++ {
			a, b := evs[i], evs[j]
			if a.System == b.System || exact[pair{a.ID, b.ID}] {
				continue
			}
			rows = append(rows, linkRow{a.ID, b.ID, "TIME_PROXIMITY", nil, "HYPOTHESIS", b.SortAt.Sub(a.SortAt).Milliseconds()})
			if len(rows) > 5000 {
				break
			}
		}
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM investigation_event_links WHERE investigation_id=$1 AND created_by_kind='SYSTEM'`, id); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_event_links (investigation_id, event_a_id, event_b_id, match_type, match_value, certainty, time_delta_ms)
				VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, id, r.a, r.b, r.matchType, r.value, r.certainty, r.delta); err != nil {
				return err
			}
		}
		return nil
	})
}

// AddLink lets a user link two events manually. Without a shared ID it can only be a hypothesis.
func (s *Service) AddLink(ctx context.Context, id, a, b uuid.UUID, matchType, value string) error {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return err
	}
	certainty := "HYPOTHESIS"
	if matchType != "TIME_PROXIMITY" && strings.TrimSpace(value) != "" {
		certainty = "EXACT"
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		var n int
		if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM investigation_events WHERE investigation_id=$1 AND id = ANY($2)`, id, []uuid.UUID{a, b}).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return apperr.Validation("both events must belong to the investigation")
		}
		if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_event_links (investigation_id, event_a_id, event_b_id, match_type, match_value, certainty, created_by_kind)
			VALUES ($1,$2,$3,$4,$5,$6,'USER')`, id, a, b, matchType, nullStr(value), certainty); err != nil {
			return database.MapError(err)
		}
		_, err := s.audit.Log(ctx, "investigation.link_added", &inv.ProjectID, "investigation", id, map[string]any{"a": a, "b": b, "type": matchType})
		return err
	})
}

// systemFindings adds deterministic findings: errors seen in the data (FACT, backed by evidence) and missing data (UNKNOWN).
func (s *Service) systemFindings(ctx context.Context, inv *Investigation) error {
	evs, err := s.events(ctx, inv.ID)
	if err != nil {
		return err
	}
	type f struct {
		class, cat, stmt string
		evidence, events []uuid.UUID
	}
	var list []f
	hasBackend := false
	for _, e := range evs {
		if e.System == "INTERNAL_BACKEND" {
			hasBackend = true
		}
		var data map[string]any
		_ = json.Unmarshal(e.Data, &data)
		lvl := strings.ToUpper(fmt.Sprint(data["level"]))
		st, _ := strconv.Atoi(fmt.Sprint(data["http_status"]))
		if st == 0 {
			st, _ = strconv.Atoi(fmt.Sprint(data["status"]))
		}
		lowerType := strings.ToLower(e.EventType)
		isErr := lvl == "ERROR" || lvl == "FATAL" || lvl == "PANIC" || st >= 400 || strings.Contains(lowerType, "error") || strings.Contains(lowerType, "fail")
		if !isErr {
			continue
		}
		msg := fmt.Sprint(data["message"])
		if msg == "<nil>" || msg == "" {
			msg = fmt.Sprint(data["msg"])
		}
		if msg == "<nil>" {
			msg = ""
		}
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		stmt := fmt.Sprintf("%s [%s] %s: %s", e.SortAt.UTC().Format("2006-01-02 15:04:05Z"), e.System, e.EventType, strings.TrimSpace(msg))
		if st >= 400 {
			stmt += fmt.Sprintf(" (HTTP %d)", st)
		}
		if e.SortBasis != "OCCURRED" {
			stmt += fmt.Sprintf(" — время по %s", strings.ToLower(e.SortBasis))
		}
		list = append(list, f{"FACT", "ERROR", stmt, []uuid.UUID{e.EvidenceID}, []uuid.UUID{e.ID}})
	}
	if !hasBackend {
		list = append(list, f{"UNKNOWN", "MISSING_EVIDENCE", "Логи backend не загружены: невозможно сопоставить внешние события с внутренней обработкой.", nil, nil})
	} else {
		// webhooks seen externally without any backend record with the same webhook id
		backendWebhooks := map[string]bool{}
		for _, e := range evs {
			if e.System == "INTERNAL_BACKEND" && e.WebhookID != nil {
				backendWebhooks[*e.WebhookID] = true
			}
		}
		for _, e := range evs {
			if e.System != "INTERNAL_BACKEND" && e.WebhookID != nil && !backendWebhooks[*e.WebhookID] {
				list = append(list, f{"UNKNOWN", "MISSING_EVIDENCE", fmt.Sprintf("В загруженных логах backend нет записей для webhook %s (%s %s). Возможно, webhook не был получен или логи неполные.", *e.WebhookID, e.System, e.EventType), nil, []uuid.UUID{e.ID}})
			}
		}
	}
	ds, err := database.CollectRows[DataSource](s.db.Q(ctx).Query(ctx, `SELECT id, source_kind, connection_id, object_type, object_id, status, requests_made,
		items_collected, started_at, finished_at, error, missing_info FROM investigation_data_sources WHERE investigation_id=$1`, inv.ID))
	if err != nil {
		return err
	}
	for _, d := range ds {
		for _, m := range d.MissingInfo {
			list = append(list, f{"UNKNOWN", "MISSING_EVIDENCE", m, nil, nil})
		}
	}
	if len(evs) == 0 {
		list = append(list, f{"UNKNOWN", "MISSING_EVIDENCE", "Не собрано ни одного события с меткой времени.", nil, nil})
	}
	return s.db.WithTx(ctx, func(ctx context.Context) error {
		for _, x := range list {
			if x.evidence == nil {
				x.evidence = []uuid.UUID{}
			}
			if x.events == nil {
				x.events = []uuid.UUID{}
			}
			if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_findings (investigation_id, classification, category, statement, evidence_ids, event_ids, created_kind)
				SELECT $1,$2,$3,$4,$5,$6,'SYSTEM' WHERE NOT EXISTS (SELECT 1 FROM investigation_findings WHERE investigation_id=$1 AND created_kind='SYSTEM' AND statement=$4 AND superseded_by IS NULL)`,
				inv.ID, x.class, x.cat, x.stmt, x.evidence, x.events); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- findings ----

var FindingCategories = []string{"WHAT", "WHEN", "TRIGGER", "SOURCE_SYSTEM", "PROPAGATION", "FAILURE_STAGE", "EXECUTED_OPS", "NOT_EXECUTED_OPS",
	"DATA_CHANGED", "DATA_UNCHANGED", "ROOT_CAUSE", "CONSEQUENCES", "ERROR", "MISSING_EVIDENCE", "RECOMMENDATION"}

type Finding struct {
	ID             uuid.UUID   `db:"id" json:"id"`
	Classification string      `db:"classification" json:"classification"`
	Category       string      `db:"category" json:"category"`
	Statement      string      `db:"statement" json:"statement"`
	EvidenceIDs    []uuid.UUID `db:"evidence_ids" json:"evidence_ids"`
	EventIDs       []uuid.UUID `db:"event_ids" json:"event_ids"`
	AIGenerated    bool        `db:"ai_generated" json:"ai_generated"`
	CreatedKind    string      `db:"created_kind" json:"created_kind"`
	CreatedAt      time.Time   `db:"created_at" json:"created_at"`
	SupersededBy   *uuid.UUID  `db:"superseded_by" json:"superseded_by"`
}

func (s *Service) Findings(ctx context.Context, id uuid.UUID) ([]Finding, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return s.findings(ctx, id)
}

func (s *Service) findings(ctx context.Context, id uuid.UUID) ([]Finding, error) {
	return database.CollectRows[Finding](s.db.Q(ctx).Query(ctx, `SELECT id, classification, category, statement, evidence_ids, event_ids, ai_generated, created_kind,
		created_at, superseded_by FROM investigation_findings WHERE investigation_id=$1 ORDER BY created_at`, id))
}

type FindingInput struct {
	Classification string      `json:"classification"`
	Category       string      `json:"category"`
	Statement      string      `json:"statement"`
	EvidenceIDs    []uuid.UUID `json:"evidence_ids"`
	EventIDs       []uuid.UUID `json:"event_ids"`
	Supersedes     *uuid.UUID  `json:"supersedes"`
	AIGenerated    bool        `json:"-"`
}

// AddFinding records a finding. A FACT must reference evidence of this investigation (enforced here and by a DB check);
// AI-generated findings can never be FACT.
func (s *Service) AddFinding(ctx context.Context, id uuid.UUID, in FindingInput) (*Finding, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"FACT", "HYPOTHESIS", "UNKNOWN"}, in.Classification) {
		return nil, apperr.Validation("classification must be FACT, HYPOTHESIS or UNKNOWN")
	}
	if !slices.Contains(FindingCategories, in.Category) {
		return nil, apperr.Validation("unknown category")
	}
	in.Statement = strings.TrimSpace(in.Statement)
	if in.Statement == "" {
		return nil, apperr.Validation("statement is required")
	}
	if in.AIGenerated && in.Classification == "FACT" {
		return nil, apperr.Rule("ai_cannot_state_fact", "AI-generated findings cannot be classified as FACT")
	}
	if in.Classification == "FACT" && len(in.EvidenceIDs) == 0 {
		return nil, apperr.Rule("fact_requires_evidence", "a FACT must reference at least one evidence item")
	}
	if in.EvidenceIDs == nil {
		in.EvidenceIDs = []uuid.UUID{}
	}
	if in.EventIDs == nil {
		in.EventIDs = []uuid.UUID{}
	}
	kind := "USER"
	if in.AIGenerated {
		kind = "AI"
	}
	var out Finding
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if len(in.EvidenceIDs) > 0 {
			var n int
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM evidence WHERE owner_kind='INVESTIGATION' AND owner_id=$1 AND id = ANY($2)`, id, in.EvidenceIDs).Scan(&n); err != nil {
				return err
			}
			if n != len(in.EvidenceIDs) {
				return apperr.Validation("evidence must belong to this investigation")
			}
		}
		var e error
		out, e = database.CollectOne[Finding](s.db.Q(ctx).Query(ctx, `INSERT INTO investigation_findings (investigation_id, classification, category, statement, evidence_ids,
			event_ids, ai_generated, created_by, created_kind) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			RETURNING id, classification, category, statement, evidence_ids, event_ids, ai_generated, created_kind, created_at, superseded_by`,
			id, in.Classification, in.Category, in.Statement, in.EvidenceIDs, in.EventIDs, in.AIGenerated, actor.UserIDPtr(ctx), kind))
		if e != nil {
			return database.MapError(e)
		}
		if in.Supersedes != nil {
			if _, e := s.db.Q(ctx).Exec(ctx, `UPDATE investigation_findings SET superseded_by=$3 WHERE id=$2 AND investigation_id=$1`, id, *in.Supersedes, out.ID); e != nil {
				return e
			}
		}
		_, e = s.audit.Log(ctx, "investigation.finding_added", &inv.ProjectID, "investigation", id, map[string]any{"classification": in.Classification, "category": in.Category, "ai": in.AIGenerated})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ---- hypotheses ----

type Hypothesis struct {
	ID                      uuid.UUID   `db:"id" json:"id"`
	Statement               string      `db:"statement" json:"statement"`
	IsRootCauseCandidate    bool        `db:"is_root_cause_candidate" json:"is_root_cause_candidate"`
	Status                  string      `db:"status" json:"status"`
	ConfirmedBy             *uuid.UUID  `db:"confirmed_by" json:"confirmed_by"`
	ConfirmationEvidenceIDs []uuid.UUID `db:"confirmation_evidence_ids" json:"confirmation_evidence_ids"`
	AIGenerated             bool        `db:"ai_generated" json:"ai_generated"`
	CreatedAt               time.Time   `db:"created_at" json:"created_at"`
}

const hypCols = `id, statement, is_root_cause_candidate, status, confirmed_by, confirmation_evidence_ids, ai_generated, created_at`

func (s *Service) Hypotheses(ctx context.Context, id uuid.UUID) ([]Hypothesis, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return database.CollectRows[Hypothesis](s.db.Q(ctx).Query(ctx, `SELECT `+hypCols+` FROM investigation_hypotheses WHERE investigation_id=$1 ORDER BY created_at`, id))
}

func (s *Service) AddHypothesis(ctx context.Context, id uuid.UUID, statement string, rootCause, aiGenerated bool) (*Hypothesis, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	statement = strings.TrimSpace(statement)
	if statement == "" {
		return nil, apperr.Validation("statement is required")
	}
	var h Hypothesis
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		var e error
		h, e = database.CollectOne[Hypothesis](s.db.Q(ctx).Query(ctx, `INSERT INTO investigation_hypotheses (investigation_id, statement, is_root_cause_candidate, ai_generated, created_by)
			VALUES ($1,$2,$3,$4,$5) RETURNING `+hypCols, id, statement, rootCause, aiGenerated, actor.UserIDPtr(ctx)))
		if e != nil {
			return e
		}
		_, e = s.audit.Log(ctx, "investigation.hypothesis_added", &inv.ProjectID, "investigation", id, map[string]any{"hypothesis_id": h.ID, "root_cause": rootCause, "ai": aiGenerated})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// DecideHypothesis confirms (only by a human, with evidence) or rejects a hypothesis.
// A confirmed root-cause candidate also produces a FACT finding (category ROOT_CAUSE).
func (s *Service) DecideHypothesis(ctx context.Context, id, hypID uuid.UUID, confirm bool, evidenceIDs []uuid.UUID, comment string) (*Hypothesis, error) {
	inv, err := s.requireEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	a := actor.From(ctx)
	if a.Kind != actor.KindUser {
		return nil, apperr.Forbidden("only a person can confirm or reject hypotheses")
	}
	if confirm && len(evidenceIDs) == 0 {
		return nil, apperr.Rule("evidence_required", "confirmation requires evidence")
	}
	if evidenceIDs == nil {
		evidenceIDs = []uuid.UUID{}
	}
	var h Hypothesis
	err = s.db.WithTx(ctx, func(ctx context.Context) error {
		if len(evidenceIDs) > 0 {
			var n int
			if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM evidence WHERE owner_kind='INVESTIGATION' AND owner_id=$1 AND id = ANY($2)`, id, evidenceIDs).Scan(&n); err != nil {
				return err
			}
			if n != len(evidenceIDs) {
				return apperr.Validation("evidence must belong to this investigation")
			}
		}
		status := "REJECTED"
		var by *uuid.UUID
		if confirm {
			status = "CONFIRMED"
			by = &a.UserID
		}
		var e error
		h, e = database.CollectOne[Hypothesis](s.db.Q(ctx).Query(ctx, `UPDATE investigation_hypotheses SET status=$3, confirmed_by=$4, confirmation_evidence_ids=$5
			WHERE id=$2 AND investigation_id=$1 AND status='OPEN' RETURNING `+hypCols, id, hypID, status, by, evidenceIDs))
		if e != nil {
			if database.IsNoRows(e) {
				return apperr.Rule("not_open", "hypothesis is not open")
			}
			return database.MapError(e)
		}
		if confirm && h.IsRootCauseCandidate {
			stmt := h.Statement
			if strings.TrimSpace(comment) != "" {
				stmt += " — " + strings.TrimSpace(comment)
			}
			if _, e := s.db.Q(ctx).Exec(ctx, `INSERT INTO investigation_findings (investigation_id, classification, category, statement, evidence_ids, created_by, created_kind)
				VALUES ($1,'FACT','ROOT_CAUSE',$2,$3,$4,'USER')`, id, stmt, evidenceIDs, a.UserID); e != nil {
				return e
			}
		}
		_, e = s.audit.Log(ctx, "investigation.hypothesis_"+strings.ToLower(status), &inv.ProjectID, "investigation", id, map[string]any{"hypothesis_id": hypID, "evidence": evidenceIDs, "comment": comment})
		return e
	})
	if err != nil {
		return nil, err
	}
	return &h, nil
}
