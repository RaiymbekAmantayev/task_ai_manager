import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate, qs } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, ErrorBox, Field, JsonView, KV, L, Modal, Notice, Page, Select, Table, useAction, useLoad } from "../ui";
import { ProjectPicker, useProjects } from "./common";

export function CustomerApprovalsPage() {
  const [f, setF] = useState({ project_id: "", status: "" });
  const list = useLoad(() => api.get("/customer-approvals" + qs({ ...f, limit: 200 })), [JSON.stringify(f)]);
  const settings = useLoad(() => api.get("/customer-approvals/settings"), []);
  const [ext, setExt] = useState(false);
  return (
    <Page title="Согласования ТЗ с заказчиком" actions={settings.data?.recorded_external_enabled && <button className="secondary" onClick={() => setExt(true)}>Зафиксировать внешнее согласование</button>}>
      <div className="filters">
        <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={["PENDING", "APPROVED", "CHANGES_REQUESTED", "REJECTED", "EXPIRED", "CANCELLED", "SUPERSEDED"]} placeholder="Любой статус" />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Согласований нет"
          columns={[
            { key: "spec_title", title: "ТЗ", render: (a: any) => <L to={`/customer-approvals/${a.id}`}>{a.spec_title} v{a.version_number}</L> },
            { key: "customer_name", title: "Заказчик" },
            { key: "contact_name", title: "Контакт" },
            { key: "channel", title: "Канал" },
            { key: "status", title: "Статус", render: (a: any) => <Badge value={a.status} /> },
            { key: "submitted_at", title: "Отправлено", render: (a: any) => fmtDate(a.submitted_at) },
            { key: "token_expires_at", title: "Действует до", render: (a: any) => fmtDate(a.token_expires_at) },
          ]}
        />
      </Card>
      {ext && <RecordExternal onClose={() => setExt(false)} onDone={list.reload} />}
    </Page>
  );
}

function RecordExternal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [projectId, setProjectId] = useState("");
  const specs = useLoad(() => (projectId ? api.get(`/specifications?project_id=${projectId}&limit=200`) : Promise.resolve({ items: [] })), [projectId]);
  const approvers = useLoad(() => (projectId ? api.get(`/projects/${projectId}/approvers`) : Promise.resolve({ items: [] })), [projectId]);
  const [form, setForm] = useState({ spec_id: "", contact_id: "", decision: "APPROVE", comment: "" });
  const [file, setFile] = useState<File | null>(null);
  const act = useAction();
  const spec = (specs.data?.items ?? []).find((s: any) => s.id === form.spec_id);
  return (
    <Modal title="Внешнее согласование (письмо / подписанный документ)" onClose={onClose}>
      <p className="muted small">Только с приложенным доказательством. Решение помечается как RECORDED_EXTERNAL и пишется в аудит.</p>
      <ErrorBox error={act.error} />
      <Field label="Проект">
        <ProjectPicker value={projectId} onChange={setProjectId} allowAll={false} />
      </Field>
      <Field label="ТЗ (текущая версия)">
        <Select value={form.spec_id} onChange={(v) => setForm({ ...form, spec_id: v })} placeholder="—" options={(specs.data?.items ?? []).map((s: any) => ({ value: s.id, label: `${s.key} ${s.title} v${s.current_version_number}` }))} />
      </Field>
      <Field label="Контакт заказчика">
        <Select value={form.contact_id} onChange={(v) => setForm({ ...form, contact_id: v })} placeholder="—" options={(approvers.data?.items ?? []).map((c: any) => ({ value: c.id, label: c.full_name }))} />
      </Field>
      <Field label="Решение">
        <Select value={form.decision} onChange={(v) => setForm({ ...form, decision: v })} options={["APPROVE", "REQUEST_CHANGES", "REJECT"]} />
      </Field>
      <Field label="Комментарий">
        <textarea value={form.comment} onChange={(e) => setForm({ ...form, comment: e.target.value })} />
      </Field>
      <Field label="Доказательство (файл)">
        <input type="file" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
      </Field>
      <button
        disabled={act.busy || !spec || !form.contact_id || !file}
        onClick={async () => {
          const buf = new Uint8Array(await file!.arrayBuffer());
          let bin = "";
          buf.forEach((b) => (bin += String.fromCharCode(b)));
          const r = await act.run(() =>
            api.post("/customer-approvals/record-external", {
              version_id: spec.current_version_id,
              contact_id: form.contact_id,
              decision: form.decision,
              comment: form.comment,
              file_name: file!.name,
              content_type: file!.type || "application/octet-stream",
              content: btoa(bin),
            }),
          );
          if (r) {
            onClose();
            onDone();
          }
        }}
      >
        Зафиксировать
      </button>
    </Modal>
  );
}

export function CustomerApprovalPage() {
  const { id = "" } = useParams();
  const { me } = useAuth();
  const d = useLoad(() => api.get(`/customer-approvals/${id}`), [id]);
  const ev = useLoad(() => api.get(`/customer-approvals/${id}/evidence`), [id]);
  const act = useAction();
  const [reason, setReason] = useState("");
  const [decision, setDecision] = useState({ decision: "APPROVE", comment: "" });
  if (d.error) return <ErrorBox error={d.error} />;
  if (!d.data) return null;
  const a = d.data.approval;
  const isApproverUser = a.channel === "DASHBOARD_USER" && a.status === "PENDING" && !me?.is_owner;
  return (
    <Page title={`Согласование: ${a.spec_title} v${a.version_number}`}>
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <div className="grid two">
        <Card title="Сведения">
          <KV
            items={[
              ["Статус", <Badge value={a.status} />],
              ["Заказчик", a.customer_name],
              ["Контакт", a.contact_name],
              ["Канал", a.channel],
              ["Уровень проверки", a.verification_level],
              ["Хэш документа", <span className="mono small">{a.document_hash}</span>],
              ["Отправил", a.submitted_by_name],
              ["Отправлено", fmtDate(a.submitted_at)],
              ["Действует до", fmtDate(a.token_expires_at)],
              ["Решение", fmtDate(a.decided_at)],
              ["Комментарий заказчика", a.decision_comment ?? "—"],
              ["ТЗ", <L to={`/specifications/${a.spec_id}`}>открыть</L>],
            ]}
          />
          {a.customer_remarks?.length > 0 && (
            <>
              <h3>Замечания по разделам</h3>
              <ul>
                {a.customer_remarks.map((r: any, i: number) => (
                  <li key={i}>
                    <b>{r.section_key}</b>: {r.text}
                  </li>
                ))}
              </ul>
            </>
          )}
          {a.status === "PENDING" && (
            <div className="row" style={{ marginTop: 12 }}>
              <input style={{ flex: 1 }} placeholder="Причина отмены" value={reason} onChange={(e) => setReason(e.target.value)} />
              <button
                className="danger"
                disabled={!reason.trim() || act.busy}
                onClick={async () => {
                  await act.run(() => api.post(`/customer-approvals/${id}/cancel`, { reason }), "Отменено");
                  d.reload();
                }}
              >
                Отменить запрос
              </button>
            </div>
          )}
          {isApproverUser && (
            <>
              <h3>Ваше решение (вы — контакт заказчика)</h3>
              <Select value={decision.decision} onChange={(v) => setDecision({ ...decision, decision: v })} options={["APPROVE", "REQUEST_CHANGES", "REJECT"]} />
              <textarea placeholder="Комментарий" value={decision.comment} onChange={(e) => setDecision({ ...decision, comment: e.target.value })} />
              <button
                onClick={async () => {
                  await act.run(() => api.post(`/customer-approvals/${id}/decision`, { ...decision, document_hash: a.document_hash }), "Решение сохранено");
                  d.reload();
                }}
              >
                Подтвердить решение
              </button>
            </>
          )}
        </Card>
        <Card title="Журнал событий">
          <Table
            rows={d.data.events}
            rowKey={(e: any) => e.event_type + e.occurred_at}
            columns={[
              { key: "occurred_at", title: "Когда", render: (e: any) => fmtDate(e.occurred_at) },
              { key: "event_type", title: "Событие", render: (e: any) => <Badge value={e.event_type} /> },
              { key: "actor_kind", title: "Кто" },
              { key: "channel", title: "Канал" },
              { key: "ip", title: "IP", render: (e: any) => e.ip ?? "—" },
            ]}
          />
        </Card>
      </div>
      <Card title="Доказательство согласования">
        {ev.data ? <JsonView value={ev.data} /> : <ErrorBox error={ev.error} />}
      </Card>
    </Page>
  );
}

export function CustomersPage() {
  const [pid, setPid] = useState("");
  const list = useLoad(() => api.get("/customers" + qs({ project_id: pid })), [pid]);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState({ name: "", kind: "COMPANY", notes: "", project_id: "" });
  const act = useAction();
  const nav = useNavigate();
  return (
    <Page title="Заказчики" actions={<button onClick={() => setOpen(true)}>Новый заказчик</button>}>
      <div className="filters">
        <ProjectPicker value={pid} onChange={setPid} />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Заказчиков нет"
          columns={[
            { key: "name", title: "Название", render: (c: any) => <L to={`/customers/${c.id}`}>{c.name}</L> },
            { key: "kind", title: "Тип" },
            { key: "status", title: "Статус", render: (c: any) => <Badge value={c.status} /> },
            { key: "projects", title: "Проектов", render: (c: any) => (c.project_ids ?? []).length },
          ]}
        />
      </Card>
      {open && (
        <Modal title="Новый заказчик" onClose={() => setOpen(false)}>
          <ErrorBox error={act.error} />
          <Field label="Название">
            <input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
          </Field>
          <Field label="Тип">
            <Select value={form.kind} onChange={(v) => setForm({ ...form, kind: v })} options={["COMPANY", "PERSON"]} />
          </Field>
          <Field label="Привязать к проекту">
            <ProjectPicker value={form.project_id} onChange={(v) => setForm({ ...form, project_id: v })} />
          </Field>
          <Field label="Заметки">
            <textarea value={form.notes} onChange={(e) => setForm({ ...form, notes: e.target.value })} />
          </Field>
          <button
            disabled={!form.name.trim() || act.busy}
            onClick={async () => {
              const c = await act.run(() => api.post("/customers", { ...form, project_id: form.project_id || null }));
              if (c) nav(`/customers/${c.id}`);
            }}
          >
            Создать
          </button>
        </Modal>
      )}
    </Page>
  );
}

export function CustomerPage() {
  const { id = "" } = useParams();
  const d = useLoad(() => api.get(`/customers/${id}`), [id]);
  const projects = useProjects();
  const act = useAction();
  const [contact, setContact] = useState<any>(null);
  const [linkPid, setLinkPid] = useState("");
  if (d.error) return <ErrorBox error={d.error} />;
  if (!d.data) return null;
  const c = d.data.customer;
  const projName = (pid: string) => projects.data?.find((p: any) => p.id === pid)?.name ?? pid.slice(0, 8);

  const saveContact = async () => {
    const body = {
      full_name: contact.full_name,
      position: contact.position || null,
      email: contact.email || null,
      phone: contact.phone || null,
      telegram_id: contact.telegram_id ? Number(contact.telegram_id) : null,
      status: contact.status || "ACTIVE",
    };
    const r = await act.run(() => (contact.id ? api.patch(`/customers/${id}/contacts/${contact.id}`, body) : api.post(`/customers/${id}/contacts`, body)), "Контакт сохранён");
    if (r) {
      setContact(null);
      d.reload();
    }
  };

  return (
    <Page title={c.name}>
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Card title="Заказчик">
        <KV items={[["Тип", c.kind], ["Статус", <Badge value={c.status} />], ["Заметки", c.notes || "—"], ["Проекты", (c.project_ids ?? []).map(projName).join(", ") || "—"]]} />
        <div className="row">
          <ProjectPicker value={linkPid} onChange={setLinkPid} allowAll />
          <button
            className="secondary"
            disabled={!linkPid}
            onClick={async () => {
              await act.run(() => api.post(`/customers/${id}/projects`, { project_id: linkPid }), "Проект привязан");
              d.reload();
            }}
          >
            Привязать проект
          </button>
        </div>
      </Card>
      <Card title="Контакты" actions={<button onClick={() => setContact({ full_name: "", status: "ACTIVE" })}>Добавить контакт</button>}>
        <Table
          rows={d.data.contacts}
          empty="Контактов нет"
          columns={[
            { key: "full_name", title: "Имя" },
            { key: "position", title: "Должность", render: (x: any) => x.position ?? "—" },
            { key: "telegram_id", title: "Telegram ID", render: (x: any) => x.telegram_id ?? "—" },
            { key: "status", title: "Статус", render: (x: any) => <Badge value={x.status} /> },
            {
              key: "rights",
              title: "Право согласовывать ТЗ",
              render: (x: any) => (
                <div className="checks">
                  {(c.project_ids ?? []).map((pid: string) => {
                    const has = (x.approver_for ?? []).includes(pid);
                    return (
                      <label key={pid} className="check">
                        <input
                          type="checkbox"
                          checked={has}
                          onChange={async (e) => {
                            await act.run(() => api.put(`/customers/${id}/contacts/${x.id}/approval-rights/${pid}`, { grant: e.target.checked }), "Права обновлены");
                            d.reload();
                          }}
                        />
                        {projName(pid)}
                      </label>
                    );
                  })}
                </div>
              ),
            },
            { key: "e", title: "", render: (x: any) => <button className="ghost small" onClick={() => setContact({ ...x })}>Изменить</button> },
          ]}
        />
        <p className="muted small">Чтобы контакт получал запросы и коды подтверждения в Telegram, укажите его числовой Telegram ID (контакт может узнать его, отправив /start боту).</p>
      </Card>
      {contact && (
        <Modal title={contact.id ? "Контакт" : "Новый контакт"} onClose={() => setContact(null)}>
          <Field label="ФИО">
            <input value={contact.full_name} onChange={(e) => setContact({ ...contact, full_name: e.target.value })} />
          </Field>
          <Field label="Должность">
            <input value={contact.position ?? ""} onChange={(e) => setContact({ ...contact, position: e.target.value })} />
          </Field>
          <Field label="Email">
            <input value={contact.email ?? ""} onChange={(e) => setContact({ ...contact, email: e.target.value })} />
          </Field>
          <Field label="Телефон">
            <input value={contact.phone ?? ""} onChange={(e) => setContact({ ...contact, phone: e.target.value })} />
          </Field>
          <Field label="Telegram ID">
            <input value={contact.telegram_id ?? ""} onChange={(e) => setContact({ ...contact, telegram_id: e.target.value.replace(/\D/g, "") })} />
          </Field>
          {contact.id && (
            <Field label="Статус">
              <Select value={contact.status} onChange={(v) => setContact({ ...contact, status: v })} options={["ACTIVE", "INACTIVE"]} />
            </Field>
          )}
          <button disabled={!contact.full_name?.trim() || act.busy} onClick={saveContact}>
            Сохранить
          </button>
        </Modal>
      )}
    </Page>
  );
}
