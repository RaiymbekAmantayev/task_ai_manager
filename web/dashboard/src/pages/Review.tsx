import { useState } from "react";
import { useParams } from "react-router-dom";
import { api, fmtDate } from "../api";
import { Badge, ErrorBox, Field, Loading, Notice, useAction, useLoad } from "../ui";

// Public customer review page: the customer reads the frozen version and decides.
export function ReviewPage() {
  const { token = "" } = useParams();
  const view = useLoad(() => api.get(`/review/${encodeURIComponent(token)}`), [token]);
  const act = useAction();
  const [code, setCode] = useState("");
  const [comment, setComment] = useState("");
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState(false);
  const v = view.data;

  if (view.loading) return <div className="review"><Loading /></div>;
  if (view.error)
    return (
      <div className="review">
        <h1>Согласование ТЗ</h1>
        <div className="alert error">Ссылка недействительна или срок её действия истёк. Обратитесь к исполнителю за новой ссылкой.</div>
      </div>
    );

  const decide = async (decision: string) => {
    const r = await act.run(
      () => api.post(`/review/${encodeURIComponent(token)}/decision`, { decision, comment, document_hash: v.document_hash, approver_name: name }),
      "Решение зафиксировано. Спасибо!",
    );
    if (r) view.reload();
  };

  const pending = v.status === "PENDING";
  const needCode = v.code_required && !v.code_verified;

  return (
    <div className="review">
      <p className="muted">{v.project_name} · {v.customer_name}</p>
      <h1>
        {v.spec_key} — {v.spec_title} <span className="muted">v{v.version_number}</span>
      </h1>
      <p>
        Статус: <Badge value={v.status} /> {v.expires_at && pending && <span className="muted small">· ссылка действует до {fmtDate(v.expires_at)}</span>}
      </p>
      <p className="muted small">
        Контрольная сумма документа (SHA-256): <span className="mono">{v.document_hash}</span>
        <br />
        Документ зафиксирован и не может быть изменён. Ваше решение относится именно к этой версии.
      </p>
      {v.change_summary && <div className="alert info">Изменения в этой версии: {v.change_summary}</div>}
      <Notice text={act.notice} />
      <ErrorBox error={act.error} />

      <div className="card doc">
        {(v.sections ?? [])
          .filter((s: any) => s.content?.trim())
          .map((s: any) => (
            <div key={s.key}>
              <h3>{s.title}</h3>
              <div className="section-body">{s.content}</div>
            </div>
          ))}
      </div>

      {pending && (
        <div className="card">
          <h2>Ваше решение</h2>
          {needCode ? (
            <>
              <p>Для подтверждения личности введите код, отправленный вам в Telegram.</p>
              <div className="row">
                <button className="secondary" disabled={act.busy} onClick={() => act.run(() => api.post(`/review/${encodeURIComponent(token)}/request-code`), "Код отправлен в Telegram.")}>
                  Отправить код
                </button>
                <Field label="Код">
                  <input value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" />
                </Field>
                <button disabled={act.busy || code.length !== 6} onClick={async () => {
                  const r = await act.run(() => api.post(`/review/${encodeURIComponent(token)}/verify`, { code }), "Личность подтверждена.");
                  if (r !== undefined || !act.error) view.reload();
                }}>
                  Подтвердить
                </button>
              </div>
            </>
          ) : (
            <>
              <Field label="Ваше имя">
                <input value={name} onChange={(e) => setName(e.target.value)} placeholder={v.contact_name} />
              </Field>
              <Field label="Комментарий" hint="Обязателен, если нужны изменения или ТЗ отклоняется.">
                <textarea value={comment} onChange={(e) => setComment(e.target.value)} />
              </Field>
              <label className="check">
                <input type="checkbox" checked={confirm} onChange={(e) => setConfirm(e.target.checked)} />
                Я прочитал(а) документ версии {v.version_number} и подтверждаю своё решение
              </label>
              <div className="actions">
                <button disabled={act.busy || !confirm} onClick={() => decide("APPROVE")}>
                  ✅ Утвердить
                </button>
                <button className="secondary" disabled={act.busy || !comment.trim()} onClick={() => decide("REQUEST_CHANGES")}>
                  ✏️ Нужны изменения
                </button>
                <button className="danger" disabled={act.busy || !comment.trim()} onClick={() => decide("REJECT")}>
                  ❌ Отклонить
                </button>
              </div>
            </>
          )}
        </div>
      )}
      {!pending && v.decided_at && <div className="alert info">Решение принято {fmtDate(v.decided_at)}.</div>}
    </div>
  );
}
