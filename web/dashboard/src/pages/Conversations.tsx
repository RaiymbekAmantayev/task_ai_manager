import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api, fmtDate, qs } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, Empty, ErrorBox, L, Loading, Page, Tabs, useAction, useLoad } from "../ui";

const FILTERS = [
  { key: "", label: "Все" },
  { key: "NEEDS_REPLY", label: "Ждут ответа" },
  { key: "CUSTOMER", label: "Клиенты" },
  { key: "UNKNOWN", label: "Незнакомые" },
  { key: "STAFF", label: "Сотрудники" },
];

const SENDER: Record<string, string> = { USER: "", BOT: "Бот", AI: "AI", OWNER: "Вы" };

function chatName(c: any): string {
  if (c.kind === "STAFF") return c.user_name || c.display_name || `Чат ${c.chat_id}`;
  if (c.kind === "CUSTOMER") return c.contact_name || c.display_name || `Чат ${c.chat_id}`;
  return c.display_name || (c.username ? "@" + c.username : `Чат ${c.chat_id}`);
}

function chatSub(c: any): string {
  const parts: string[] = [];
  if (c.customer_name) parts.push(c.customer_name);
  if (c.username) parts.push("@" + c.username);
  if (c.telegram_user_id) parts.push("ID " + c.telegram_user_id);
  return parts.join(" · ");
}

export function ConversationsPage() {
  const { me } = useAuth();
  const [params, setParams] = useSearchParams();
  const selected = params.get("chat") ?? "";
  const [kind, setKind] = useState(params.get("kind") ?? "");
  const [q, setQ] = useState("");
  const [search, setSearch] = useState("");
  const chats = useLoad(() => api.get("/conversations" + qs({ kind, q: search, limit: 200 })), [kind, search]);

  // Refresh the list every 20 s so new messages show up without reloading the page.
  useEffect(() => {
    const t = setInterval(() => chats.reload(), 20000);
    return () => clearInterval(t);
  }, [chats.reload]);

  if (!me?.is_owner) {
    return (
      <Page title="Переписки">
        <Empty text="Переписки доступны только владельцу системы." />
      </Page>
    );
  }
  const select = (id: string) => setParams(id ? { chat: id } : {});
  return (
    <Page title="Переписки" actions={<L to="/services">Настроить AI-ответы →</L>}>
      <div className="filters">
        <Tabs tabs={FILTERS} active={kind} onChange={setKind} />
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setSearch(q);
          }}
        >
          <input placeholder="Поиск: имя, @username, текст сообщения" value={q} onChange={(e) => setQ(e.target.value)} style={{ minWidth: 280 }} />
        </form>
      </div>
      <ErrorBox error={chats.error} />
      <div className="chat-layout">
        <Card>
          <div className="chat-list">
            {!chats.data && <Loading />}
            {chats.data?.items?.length === 0 && <Empty text={kind || search ? "Ничего не найдено" : "Пока никто не писал боту"} />}
            {chats.data?.items?.map((c: any) => (
              <button key={c.chat_id} className={"chat-item" + (String(c.chat_id) === selected ? " active" : "")} onClick={() => select(String(c.chat_id))}>
                <div className="row1">
                  <span className="name">{chatName(c)}</span>
                  <span className="when">{fmtDate(c.last_message_at)}</span>
                </div>
                <div className="last">
                  {c.last_direction === "OUT" ? "→ " : ""}
                  {c.last_text}
                </div>
                <div className="tags">
                  <Badge value={c.kind} />
                  {c.needs_reply && <span className="badge red">Ждёт ответа</span>}
                  {c.drafts > 0 && <span className="badge amber">Черновик AI: {c.drafts}</span>}
                  {c.unread > 0 && <span className="badge blue">Новых: {c.unread}</span>}
                </div>
              </button>
            ))}
          </div>
        </Card>
        {selected ? <ChatPanel key={selected} chatId={selected} onChange={chats.reload} /> : <Card><Empty text="Выберите переписку слева" /></Card>}
      </div>
    </Page>
  );
}

function ChatPanel({ chatId, onChange }: { chatId: string; onChange: () => void }) {
  const view = useLoad(() => api.get(`/conversations/${chatId}`), [chatId]);
  const act = useAction();
  const [text, setText] = useState("");
  const [editing, setEditing] = useState<Record<number, string>>({});
  const bottom = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const t = setInterval(() => view.reload(), 15000);
    return () => clearInterval(t);
  }, [view.reload]);
  useEffect(() => {
    bottom.current?.scrollIntoView({ block: "end" });
  }, [view.data?.messages?.length]);

  const c = view.data?.chat;
  const refresh = () => {
    view.reload();
    onChange();
  };
  return (
    <Card
      title={c ? chatName(c) : "…"}
      actions={
        c?.needs_reply && (
          <button className="ghost small" disabled={act.busy} onClick={async () => (await act.run(() => api.post(`/conversations/${chatId}/resolve`))) !== undefined && refresh()}>
            Отметить как решённый
          </button>
        )
      }
    >
      {c && (
        <div className="muted small" style={{ marginBottom: 10 }}>
          <Badge value={c.kind} /> {chatSub(c)}
          {c.kind === "UNKNOWN" && " · не зарегистрирован. Чтобы бот узнавал человека, добавьте его Telegram ID в карточку заказчика."}
        </div>
      )}
      <ErrorBox error={act.error || view.error} />
      <div className="messages">
        {!view.data && <Loading />}
        {view.data?.has_more && <div className="muted small">Показаны последние 200 сообщений</div>}
        {view.data?.messages?.map((m: any) => {
          const cls = ["msg", m.direction === "IN" ? "in" : "out", m.sender === "AI" ? "ai" : "", m.status.toLowerCase()].join(" ");
          const who = m.direction === "IN" ? (c ? chatName(c) : "") : m.sender === "OWNER" ? m.sent_by_name || "Вы" : SENDER[m.sender];
          if (m.status === "DRAFT") {
            const value = editing[m.id] ?? m.text;
            return (
              <div key={m.id} className={cls}>
                <div className="small" style={{ fontWeight: 600, marginBottom: 6 }}>Черновик ответа AI — клиент его ещё не видел</div>
                <textarea value={value} onChange={(e) => setEditing({ ...editing, [m.id]: e.target.value })} style={{ width: "100%", minHeight: 80 }} />
                <div className="actions" style={{ marginTop: 6 }}>
                  <button
                    className="small"
                    disabled={act.busy || !value.trim()}
                    onClick={async () => (await act.run(() => api.post(`/conversations/messages/${m.id}/send`, { text: value }))) && refresh()}
                  >
                    Отправить клиенту
                  </button>
                  <button
                    className="ghost small"
                    disabled={act.busy}
                    onClick={async () => (await act.run(() => api.post(`/conversations/messages/${m.id}/discard`))) !== undefined && refresh()}
                  >
                    Не отправлять
                  </button>
                </div>
              </div>
            );
          }
          return (
            <div key={m.id} className={cls}>
              {m.text}
              <div className="meta">
                {who && <strong>{who} · </strong>}
                {fmtDate(m.created_at)}
                {m.status === "FAILED" && " · не доставлено"}
                {m.status === "DISCARDED" && " · черновик отклонён"}
              </div>
            </div>
          );
        })}
        <div ref={bottom} />
      </div>
      <div className="composer">
        <textarea placeholder="Ваш ответ — уйдёт в Telegram от имени бота" value={text} onChange={(e) => setText(e.target.value)} />
        <button
          disabled={act.busy || !text.trim()}
          onClick={async () => {
            const r = await act.run(() => api.post(`/conversations/${chatId}/messages`, { text }));
            if (r) {
              setText("");
              refresh();
            }
          }}
        >
          Отправить
        </button>
      </div>
    </Card>
  );
}
