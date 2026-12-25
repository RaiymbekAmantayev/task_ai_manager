import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, Empty, ErrorBox, Field, KV, L, Loading, Modal, Notice, Page, Select, useAction, useLoad } from "../ui";

const MODES = [
  { value: "OFF", label: "Выключено — AI никому не отвечает" },
  { value: "CONTACTS", label: "Сотрудникам и известным клиентам (с Telegram ID в карточке заказчика)" },
  { value: "EVERYONE", label: "Всем, кто напишет боту" },
];

const TEXT_FILES = ".txt,.md,.markdown,.csv,.json,.html,.htm,.xml,.yaml,.yml,.log";

function OwnerOnly({ title }: { title: string }) {
  return (
    <Page title={title}>
      <Empty text="Этот раздел доступен только владельцу системы." />
    </Page>
  );
}

function SupportSettings() {
  const s = useLoad(() => api.get("/support/settings"), []);
  const act = useAction();
  const save = async (patch: any) => {
    const r = await act.run(() => api.put("/support/settings", patch), "Сохранено");
    if (r) s.setData(r);
  };
  if (!s.data) return <Loading />;
  return (
    <Card title="Как бот отвечает клиентам">
      <ErrorBox error={act.error || s.error} />
      <Notice text={act.notice} />
      <Field label="Кому AI отвечает в Telegram" hint="Остальным бот ответит как раньше. Вопросы без ответа всегда приходят вам в «Переписки».">
        <Select value={s.data.mode} onChange={(v) => save({ mode: v })} options={MODES} />
      </Field>
      <div className="row">
        <Field label="Режим ответа">
          <Select
            value={s.data.auto_answer ? "auto" : "draft"}
            onChange={(v) => save({ auto_answer: v === "auto" })}
            options={[
              { value: "auto", label: "Сразу отправлять ответ AI клиенту" },
              { value: "draft", label: "Сначала показывать мне черновик" },
            ]}
          />
        </Field>
        <Field label="Лимит AI-ответов на один чат в сутки">
          <input
            type="number"
            min={1}
            max={500}
            defaultValue={s.data.daily_limit_per_chat}
            onBlur={(e) => {
              const n = Number(e.target.value);
              if (n && n !== s.data.daily_limit_per_chat) save({ daily_limit_per_chat: n });
            }}
          />
        </Field>
      </div>
      <p className="muted small">
        AI отвечает только по материалам этой страницы. Если ответа нет, вопрос про оплату, договор или жалобу — AI честно скажет, что передал вопрос менеджеру, а вам придёт
        уведомление. Расходы идут из общего AI-бюджета; месячный лимит превысить нельзя.
      </p>
    </Card>
  );
}

function TryAnswer() {
  const [q, setQ] = useState("");
  const act = useAction();
  const [ans, setAns] = useState<any>(null);
  return (
    <Card title="Проверить ответ AI">
      <p className="muted small">Задайте вопрос так, как его написал бы клиент. Ответ никуда не отправляется — это проверка.</p>
      <div className="composer">
        <textarea placeholder="Например: Сколько стоит подключение и есть ли пробный период?" value={q} onChange={(e) => setQ(e.target.value)} />
        <button
          disabled={act.busy || !q.trim()}
          onClick={async () => {
            setAns(null);
            const r = await act.run(() => api.post("/support/test", { question: q }));
            if (r) setAns(r);
          }}
        >
          {act.busy ? "Думаю…" : "Спросить"}
        </button>
      </div>
      <ErrorBox error={act.error} />
      {ans && (
        <>
          <div className="answer-box">{ans.answer || "AI не нашёл ответа в материалах."}</div>
          <div className="muted small" style={{ marginTop: 6 }}>
            {ans.needs_human ? "⚠ AI передал бы этот вопрос менеджеру. " : "✓ AI ответил бы сам. "}
            {ans.services?.length ? `Сервисы: ${ans.services.join(", ")}. ` : ""}
            Стоимость: ${ans.cost_usd?.toFixed(4)} · модель {ans.model}
            {ans.is_test && " · тестовый провайдер (MOCK)"}
          </div>
        </>
      )}
    </Card>
  );
}

export function ServicesPage() {
  const { me } = useAuth();
  const nav = useNavigate();
  const [archived, setArchived] = useState(false);
  const list = useLoad(() => (me?.is_owner ? api.get(`/support/services${archived ? "?archived=true" : ""}`) : Promise.resolve({ items: [] })), [archived]);
  const [creating, setCreating] = useState<any>(null);
  const act = useAction();
  if (!me?.is_owner) return <OwnerOnly title="Сервисы и AI-ответы" />;
  const items: any[] = list.data?.items ?? [];
  return (
    <Page title="Сервисы и AI-ответы" actions={<button onClick={() => setCreating({ name: "", summary: "", website: "" })}>+ Добавить сервис</button>}>
      <Card title="Как это работает">
        <ol className="steps">
          <li className={items.length ? "done" : ""}>
            <span className="step-mark">1</span>
            <div>
              <div className="step-title">Добавьте сервис</div>
              <div className="step-desc">Например: amoCRM, Wazzup, ваш собственный продукт. Укажите кратко, что это и для кого.</div>
            </div>
          </li>
          <li className={items.some((s) => s.doc_count > 0) ? "done" : ""}>
            <span className="step-mark">2</span>
            <div>
              <div className="step-title">Загрузите материалы</div>
              <div className="step-desc">Тарифы, инструкции, условия, частые вопросы — вставьте текст или загрузите файл (.txt, .md, .csv, .html).</div>
            </div>
          </li>
          <li className={items.some((s) => s.ai_studied_at) ? "done" : ""}>
            <span className="step-mark">3</span>
            <div>
              <div className="step-title">Нажмите «AI, изучи»</div>
              <div className="step-desc">AI прочитает материалы, составит обзор и частые вопросы и покажет, чего не хватает для ответов клиентам.</div>
            </div>
          </li>
          <li>
            <span className="step-mark">4</span>
            <div>
              <div className="step-title">Проверьте ответ и включите для клиентов</div>
              <div className="step-desc">Задайте тестовый вопрос ниже и выберите, кому бот отвечает. Все диалоги видны в «Переписках».</div>
            </div>
          </li>
        </ol>
      </Card>
      <ErrorBox error={list.error || act.error} />
      <Card
        title="Сервисы"
        actions={
          <label className="small muted">
            <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} /> показать архив
          </label>
        }
      >
        {!list.data && <Loading />}
        {list.data && items.length === 0 && <Empty text="Сервисов пока нет. Нажмите «Добавить сервис»." />}
        <div className="svc-grid">
          {items.map((s) => (
            <L key={s.id} to={`/services/${s.id}`}>
              <div className="svc-card">
                <h3>{s.name}</h3>
                <p>{s.summary || "Без описания"}</p>
                <div className="tags" style={{ display: "flex", gap: 4, flexWrap: "wrap" }}>
                  {s.status !== "ACTIVE" && <Badge value={s.status} />}
                  <span className="badge gray">Документов: {s.doc_count}</span>
                  {s.ai_study_status === "RUNNING" && <span className="badge amber">AI изучает…</span>}
                  {s.ai_studied_at ? <span className="badge green">Изучено AI</span> : <span className="badge gray">Не изучено</span>}
                </div>
              </div>
            </L>
          ))}
        </div>
      </Card>
      <div className="grid two">
        <SupportSettings />
        <TryAnswer />
      </div>
      {creating && (
        <Modal title="Новый сервис" onClose={() => setCreating(null)}>
          <Field label="Название">
            <input autoFocus value={creating.name} onChange={(e) => setCreating({ ...creating, name: e.target.value })} placeholder="amoCRM" />
          </Field>
          <Field label="Кратко: что это и для кого" hint="Одно-два предложения. AI видит это описание всегда.">
            <textarea value={creating.summary} onChange={(e) => setCreating({ ...creating, summary: e.target.value })} />
          </Field>
          <Field label="Сайт (необязательно)">
            <input value={creating.website} onChange={(e) => setCreating({ ...creating, website: e.target.value })} placeholder="https://…" />
          </Field>
          <div className="actions">
            <button
              disabled={!creating.name.trim() || act.busy}
              onClick={async () => {
                const r: any = await act.run(() => api.post("/support/services", creating));
                if (r) nav(`/services/${r.id}`);
              }}
            >
              Создать и добавить материалы
            </button>
          </div>
          <ErrorBox error={act.error} />
        </Modal>
      )}
    </Page>
  );
}

function readFile(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result ?? ""));
    r.onerror = () => reject(new Error("Не удалось прочитать файл"));
    r.readAsText(file);
  });
}

export function ServicePage() {
  const { id } = useParams();
  const { me } = useAuth();
  const sv = useLoad(() => api.get(`/support/services/${id}`), [id]);
  const act = useAction();
  const [doc, setDoc] = useState<any>(null);
  const [edit, setEdit] = useState<any>(null);
  const [overview, setOverview] = useState<string | null>(null);
  const s = sv.data;
  const studying = s?.ai_study_status === "RUNNING";

  // While the AI studies the service, poll every 3 s.
  useEffect(() => {
    if (!studying) return;
    const t = setInterval(() => sv.reload(), 3000);
    return () => clearInterval(t);
  }, [studying, sv.reload]);

  if (!me?.is_owner) return <OwnerOnly title="Сервис" />;
  if (!s) return <Page title="Сервис">{sv.error ? <ErrorBox error={sv.error} /> : <Loading />}</Page>;

  const saveService = async (patch: any, msg = "Сохранено") => {
    const r = await act.run(() => api.patch(`/support/services/${id}`, patch), msg);
    if (r) sv.setData(r);
    return r;
  };

  return (
    <Page
      title={s.name}
      hint={<L to="/services">← Все сервисы</L>}
      actions={
        <>
          <button onClick={() => setDoc({ title: "", content: "", source: "" })}>+ Материал</button>
          <button
            className="secondary"
            disabled={studying || act.busy || (s.documents.length === 0 && !s.summary)}
            onClick={async () => {
              const r = await act.run(() => api.post(`/support/services/${id}/study`), "AI начал изучать материалы — это займёт до пары минут");
              if (r) sv.reload();
            }}
          >
            {studying ? "AI изучает…" : s.ai_studied_at ? "AI, изучи заново" : "AI, изучи материалы"}
          </button>
        </>
      }
    >
      <ErrorBox error={act.error || sv.error} />
      <Notice text={act.notice} />
      {s.ai_study_status === "FAILED" && <div className="alert error">AI не смог изучить материалы: {s.ai_study_error}</div>}
      <div className="grid two">
        <Card title="О сервисе" actions={<button className="ghost small" onClick={() => setEdit({ name: s.name, summary: s.summary, website: s.website ?? "" })}>Изменить</button>}>
          <KV
            items={[
              ["Кратко", s.summary || <span className="muted">не указано</span>],
              ["Сайт", s.website ? <a href={s.website} target="_blank" rel="noreferrer">{s.website}</a> : "—"],
              ["Статус", <Badge value={s.status} />],
              ["Материалов", `${s.doc_count} (${Math.round(s.chars / 1000)} тыс. знаков)`],
              ["Изучено AI", s.ai_studied_at ? fmtDate(s.ai_studied_at) : "ещё нет"],
            ]}
          />
          <div className="actions" style={{ marginTop: 10 }}>
            {s.status === "ACTIVE" ? (
              <button className="ghost small" onClick={() => saveService({ status: "ARCHIVED" }, "Сервис перенесён в архив: AI больше не использует его в ответах")}>
                В архив
              </button>
            ) : (
              <button className="ghost small" onClick={() => saveService({ status: "ACTIVE" }, "Сервис снова активен")}>
                Вернуть из архива
              </button>
            )}
          </div>
        </Card>
        <Card title="Чего не хватает для ответов клиентам">
          {s.ai_gaps?.length ? (
            <ul>
              {s.ai_gaps.map((g: string, i: number) => (
                <li key={i}>{g}</li>
              ))}
            </ul>
          ) : (
            <p className="muted">{s.ai_studied_at ? "AI не нашёл пробелов." : "Появится после того, как AI изучит материалы."}</p>
          )}
        </Card>
      </div>

      <Card
        title="Обзор и частые вопросы (подготовил AI)"
        actions={
          s.ai_overview != null &&
          (overview === null ? (
            <button className="ghost small" onClick={() => setOverview(s.ai_overview ?? "")}>Исправить</button>
          ) : (
            <>
              <button className="small" disabled={act.busy} onClick={async () => (await saveService({ ai_overview: overview })) && setOverview(null)}>
                Сохранить
              </button>
              <button className="ghost small" onClick={() => setOverview(null)}>Отмена</button>
            </>
          ))
        }
      >
        {overview !== null ? (
          <textarea className="tall" value={overview} onChange={(e) => setOverview(e.target.value)} style={{ width: "100%", minHeight: 320 }} />
        ) : s.ai_overview ? (
          <div className="overview">{s.ai_overview}</div>
        ) : (
          <p className="muted">Нажмите «AI, изучи материалы». Обзор используется в ответах клиентам — проверьте его и исправьте, если AI ошибся.</p>
        )}
      </Card>

      <Card title="Материалы">
        {s.documents.length === 0 ? (
          <Empty text="Материалов нет. Добавьте тарифы, инструкции, условия, FAQ." />
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>Название</th>
                  <th>Начало текста</th>
                  <th>Размер</th>
                  <th>Обновлён</th>
                </tr>
              </thead>
              <tbody>
                {s.documents.map((d: any) => (
                  <tr key={d.id}>
                    <td>
                      <a href="#" onClick={(e) => { e.preventDefault(); setDoc({ ...d }); }}>{d.title}</a>
                    </td>
                    <td className="small muted">{d.content.slice(0, 140)}…</td>
                    <td className="small">{Math.max(1, Math.round(d.content.length / 1000))} тыс. знаков</td>
                    <td className="small">{fmtDate(d.updated_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      {doc && <DocumentModal serviceId={id!} doc={doc} onClose={() => setDoc(null)} onSaved={() => { setDoc(null); sv.reload(); }} />}

      {edit && (
        <Modal title="Сервис" onClose={() => setEdit(null)}>
          <Field label="Название">
            <input value={edit.name} onChange={(e) => setEdit({ ...edit, name: e.target.value })} />
          </Field>
          <Field label="Кратко: что это и для кого">
            <textarea value={edit.summary} onChange={(e) => setEdit({ ...edit, summary: e.target.value })} />
          </Field>
          <Field label="Сайт">
            <input value={edit.website} onChange={(e) => setEdit({ ...edit, website: e.target.value })} />
          </Field>
          <div className="actions">
            <button disabled={act.busy || !edit.name.trim()} onClick={async () => (await saveService(edit)) && setEdit(null)}>
              Сохранить
            </button>
          </div>
        </Modal>
      )}
    </Page>
  );
}

function DocumentModal({ serviceId, doc, onClose, onSaved }: { serviceId: string; doc: any; onClose: () => void; onSaved: () => void }) {
  const [d, setD] = useState<any>(doc);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const act = useAction();
  return (
    <Modal title={d.id ? "Материал" : "Новый материал"} onClose={onClose}>
      {!d.id && (
        <Field label="Загрузить текстовый файл" hint="Поддерживаются .txt, .md, .csv, .json, .html. Из PDF и Word скопируйте текст и вставьте ниже.">
          <input
            type="file"
            accept={TEXT_FILES}
            onChange={async (e) => {
              const f = e.target.files?.[0];
              if (!f) return;
              if (f.size > 900_000) {
                act.setError(new Error("Файл больше 900 КБ — разделите его на части"));
                return;
              }
              const text = await readFile(f);
              setD({ ...d, title: d.title || f.name.replace(/\.[^.]+$/, ""), content: text, source: f.name });
            }}
          />
        </Field>
      )}
      <Field label="Название">
        <input value={d.title} onChange={(e) => setD({ ...d, title: e.target.value })} placeholder="Тарифы 2026" />
      </Field>
      <Field label="Текст">
        <textarea className="tall" value={d.content} onChange={(e) => setD({ ...d, content: e.target.value })} style={{ minHeight: 280 }} placeholder="Вставьте сюда текст: тарифы, инструкцию, условия, ответы на частые вопросы…" />
      </Field>
      <ErrorBox error={act.error} />
      <div className="actions">
        <button
          disabled={act.busy || !d.content?.trim() || !(d.title?.trim() || d.source)}
          onClick={async () => {
            const body = { title: d.title, content: d.content, source: d.source };
            const r = await act.run(() => (d.id ? api.patch(`/support/documents/${d.id}`, body) : api.post(`/support/services/${serviceId}/documents`, body)));
            if (r) onSaved();
          }}
        >
          Сохранить
        </button>
        {d.id &&
          (confirmDelete ? (
            <button className="danger" disabled={act.busy} onClick={async () => (await act.run(() => api.del(`/support/documents/${d.id}`))) !== undefined && onSaved()}>
              Да, удалить навсегда
            </button>
          ) : (
            <button className="ghost" onClick={() => setConfirmDelete(true)}>
              Удалить
            </button>
          ))}
      </div>
    </Modal>
  );
}
