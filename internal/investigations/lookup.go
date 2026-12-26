package investigations

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/connectors"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/permissions"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

// LookupAmoLead reads one amoCRM deal with its history through a configured read-only connection,
// for a quick answer in chat. host is the account from the link the user sent: only a connection of
// that same account is used. It tries the projects in order and returns the project it used.
func (s *Service) LookupAmoLead(ctx context.Context, projectIDs []uuid.UUID, host, leadID string) (uuid.UUID, *connectors.ExternalObject, *connectors.EventHistory, error) {
	for _, pid := range projectIDs {
		if ok, _ := s.perms.Has(ctx, permissions.CreateInvestigation, &pid); !ok {
			continue
		}
		list, err := database.CollectRows[Connection](s.db.Q(ctx).Query(ctx, connSelect+` WHERE project_id=$1 AND external_system_code='AMOCRM' AND status IN ('ACTIVE','ERROR') ORDER BY created_at`, pid))
		if err != nil {
			return uuid.Nil, nil, nil, err
		}
		for i := range list {
			c := &list[i]
			u, err := url.Parse(c.BaseURL)
			if err != nil || !strings.EqualFold(u.Hostname(), host) {
				continue
			}
			if ok, err := s.canUseConnection(ctx, c.ID); err != nil || !ok {
				continue
			}
			conn, err := s.connectorFor(ctx, c)
			if err != nil {
				return uuid.Nil, nil, nil, err
			}
			obj, err := conn.GetObject(ctx, connectors.ObjectRequest{ObjectType: "lead", ObjectID: leadID})
			if err != nil {
				return uuid.Nil, nil, nil, err
			}
			hist, err := conn.GetHistory(ctx, connectors.HistoryRequest{ObjectType: "lead", ObjectID: leadID})
			if err != nil {
				return uuid.Nil, nil, nil, err
			}
			_, _ = s.audit.Log(ctx, "investigation.quick_lookup", &pid, "external_connection", c.ID, map[string]any{"object": "lead", "id": leadID})
			return pid, obj, hist, nil
		}
	}
	return uuid.Nil, nil, nil, apperr.Rule("no_connection", "нет подключения к этому аккаунту amoCRM")
}

// PersonLookup is what the connected systems know about a person named in a chat message.
type PersonLookup struct {
	ProjectID uuid.UUID // project of the connection used (amoCRM first)
	Leads     []LeadWithHistory
	Students  []connectors.ExternalObject
	Checked   []string // systems that were searched successfully
	Failed    []string // systems that could not be searched
}

type LeadWithHistory struct {
	Object  *connectors.ExternalObject
	History *connectors.EventHistory
}

// LookupPerson searches amoCRM and HolliHop for a phone number or a name. Queries are tried in order
// until a system returns something. Only read requests are made.
func (s *Service) LookupPerson(ctx context.Context, projectIDs []uuid.UUID, queries []string) (*PersonLookup, error) {
	res := &PersonLookup{}
	for _, system := range []string{"AMOCRM", "HOLLIHOP"} {
		conn, pid, c, err := s.firstConnection(ctx, projectIDs, system)
		if err != nil {
			return nil, err
		}
		if c == nil {
			res.Failed = append(res.Failed, system+": нет подключения")
			continue
		}
		searcher, ok := conn.(connectors.Searcher)
		if !ok {
			continue
		}
		var found []connectors.ExternalObject
		for _, q := range queries {
			if found, err = searcher.Search(ctx, q, 3); err != nil || len(found) > 0 {
				break
			}
		}
		if err != nil {
			s.log.Warn("person lookup", "system", system, "err", err)
			res.Failed = append(res.Failed, system+": запрос не прошёл")
			continue
		}
		res.Checked = append(res.Checked, system)
		if res.ProjectID == uuid.Nil {
			res.ProjectID = pid
		}
		_, _ = s.audit.Log(ctx, "investigation.person_search", &pid, "external_connection", c.ID, map[string]any{"system": system, "found": len(found)})
		if system == "HOLLIHOP" {
			res.Students = found
			continue
		}
		for _, f := range found {
			obj, err := conn.GetObject(ctx, connectors.ObjectRequest{ObjectType: "lead", ObjectID: f.ID})
			if err != nil {
				continue
			}
			hist, err := conn.GetHistory(ctx, connectors.HistoryRequest{ObjectType: "lead", ObjectID: f.ID})
			if err != nil {
				hist = &connectors.EventHistory{}
			}
			res.Leads = append(res.Leads, LeadWithHistory{Object: obj, History: hist})
		}
	}
	return res, nil
}

// firstConnection returns the first usable connection of the system among the projects.
func (s *Service) firstConnection(ctx context.Context, projectIDs []uuid.UUID, system string) (connectors.ExternalSystemConnector, uuid.UUID, *Connection, error) {
	for _, pid := range projectIDs {
		if ok, _ := s.perms.Has(ctx, permissions.CreateInvestigation, &pid); !ok {
			continue
		}
		c, err := s.activeConnection(ctx, pid, system)
		if err != nil {
			return nil, uuid.Nil, nil, err
		}
		if c == nil {
			continue
		}
		if ok, err := s.canUseConnection(ctx, c.ID); err != nil || !ok {
			continue
		}
		conn, err := s.connectorFor(ctx, c)
		if err != nil {
			return nil, uuid.Nil, nil, err
		}
		return conn, pid, c, nil
	}
	return nil, uuid.Nil, nil, nil
}
