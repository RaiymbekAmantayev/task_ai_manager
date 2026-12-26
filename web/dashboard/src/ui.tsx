import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Link, useLocation } from "react-router-dom";
import { ApiError } from "./api";
import { label, pageHints } from "./labels";

// ---------- data loading ----------

export function useLoad<T>(fn: () => Promise<T>, deps: unknown[] = []) {
  const [data, setData] = useState<T | undefined>();
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [loading, setLoading] = useState(true);
  const reload = useCallback(async () => {
    setLoading(true);
    try {
      setData(await fn());
      setError(null);
    } catch (e) {
      setError(e as Error);
    } finally {
      setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  useEffect(() => {
    reload();
  }, [reload]);
  return { data, error, loading, reload, setData };
}

/** useAction wraps a mutation: tracks busy state and the last error. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [notice, setNotice] = useState<string>("");
  const run = async <T,>(fn: () => Promise<T>, success?: string): Promise<T | undefined> => {
    setBusy(true);
    setError(null);
    setNotice("");
    try {
      const r = await fn();
      if (success) setNotice(success);
      return r;
    } catch (e) {
      setError(e as Error);
      return undefined;
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, notice, run, setError };
}

// ---------- layout primitives ----------

export function Page({ title, actions, children, hint }: { title: ReactNode; actions?: ReactNode; children: ReactNode; hint?: ReactNode }) {
  const loc = useLocation();
  const segs = loc.pathname.split("/").filter(Boolean);
  // The explanation is shown on list pages only (one path segment), not on every detail page.
  const auto = segs.length <= 1 ? pageHints[segs[0] ?? ""] : undefined;
  const text = hint ?? auto;
  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>{title}</h1>
          {text && <p className="page-hint">{text}</p>}
        </div>
        <div className="actions">{actions}</div>
      </div>
      {children}
    </div>
  );
}

export function Card({ title, actions, children }: { title?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="card">
      {(title || actions) && (
        <div className="card-head">
          <h2>{title}</h2>
          <div className="actions">{actions}</div>
        </div>
      )}
      {children}
    </section>
  );
}

export function ErrorBox({ error }: { error: Error | null | undefined }) {
  if (!error) return null;
  const e = error as ApiError;
  return (
    <div className="alert error">
      <strong>{e.code ? e.code : "Ошибка"}:</strong> {e.message}
      {e.details && Object.keys(e.details).length > 0 && <pre>{JSON.stringify(e.details, null, 2)}</pre>}
    </div>
  );
}

export function Notice({ text }: { text?: string }) {
  return text ? <div className="alert ok">{text}</div> : null;
}

export function Loading({ show = true }: { show?: boolean }) {
  return show ? <div className="muted">Загрузка…</div> : null;
}

export function Empty({ text = "Нет данных" }: { text?: string }) {
  return <div className="empty">{text}</div>;
}

const tone: Record<string, string> = {
  APPROVED: "green", DONE: "green", SUCCEEDED: "green", ACCEPTED: "green", HEALTHY: "green", AI_AVAILABLE: "green", ACTIVE: "green",
  APPROVED_INTERNALLY: "green", CLOSED: "gray", ROOT_CAUSE_CONFIRMED: "green", COMPLETED: "green", FACT: "green", EXACT: "green", CONFIRMED: "green",
  PENDING: "amber", RESERVED: "amber", RUNNING: "amber", IN_PROGRESS: "amber", COLLECTING: "amber", WAITING_FOR_CUSTOMER: "amber",
  WAITING_CUSTOMER_APPROVAL: "amber", REVIEW: "amber", HYPOTHESIS: "amber", PROPOSED: "amber", DEGRADED: "amber", FALLBACK_MODE: "amber",
  WAITING_FALLBACK: "amber", HALF_OPEN: "amber", WAITING_FOR_ACCESS: "amber", P2: "amber", MEDIUM: "amber",
  FAILED: "red", REJECTED: "red", BLOCKED: "red", CANCELLED: "gray", DOWN: "red", OPEN: "red", AI_UNAVAILABLE: "red", AI_BUDGET_EXCEEDED: "red",
  CHANGES_REQUESTED: "red", CRITICAL: "red", HIGH: "red", P1: "red", ERROR: "red", REJECTED_BUDGET: "red", EXPIRED: "gray", SUPERSEDED: "gray",
  ROOT_CAUSE_NOT_CONFIRMED: "red", UNKNOWN: "gray", STAFF: "blue", CUSTOMER: "green", CONNECTED: "green", SENT: "green", DISCARDED: "gray", DRAFT: "amber", AI_DISABLED: "gray", DEACTIVATED: "gray", ARCHIVED: "gray",
};

export function Badge({ value, title }: { value?: string | null; title?: string }) {
  if (!value) return null;
  return (
    <span className={"badge " + (tone[value] ?? "blue")} title={title ?? value}>
      {label(value)}
    </span>
  );
}

export interface Column<T> {
  key: string;
  title: ReactNode;
  render?: (row: T) => ReactNode;
  className?: string;
}

export function Table<T extends Record<string, any>>({ rows, columns, empty, rowKey }: { rows?: T[]; columns: Column<T>[]; empty?: string; rowKey?: (r: T) => string }) {
  if (!rows) return <Loading />;
  if (rows.length === 0) return <Empty text={empty} />;
  return (
    <div className="table-wrap">
      <table>
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.key} className={c.className}>
                {c.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={rowKey ? rowKey(r) : (r.id ?? i)}>
              {columns.map((c) => (
                <td key={c.key} className={c.className}>
                  {c.render ? c.render(r) : String(r[c.key] ?? "—")}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: ReactNode }) {
  return (
    <label className="field">
      <span className="label">{label}</span>
      {children}
      {hint && <span className="hint">{hint}</span>}
    </label>
  );
}

export function Select({ value, onChange, options, placeholder }: { value: string; onChange: (v: string) => void; options: (string | { value: string; label: string })[]; placeholder?: string }) {
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)}>
      {placeholder !== undefined && <option value="">{placeholder}</option>}
      {options.map((o) => {
        const v = typeof o === "string" ? o : o.value;
        const l = typeof o === "string" ? label(o) : o.label;
        return (
          <option key={v} value={v}>
            {l}
          </option>
        );
      })}
    </select>
  );
}

export function Tabs({ tabs, active, onChange }: { tabs: { key: string; label: ReactNode }[]; active: string; onChange: (k: string) => void }) {
  return (
    <div className="tabs">
      {tabs.map((t) => (
        <button key={t.key} className={t.key === active ? "tab active" : "tab"} onClick={() => onChange(t.key)}>
          {t.label}
        </button>
      ))}
    </div>
  );
}

export function KV({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="kv">
      {items.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v ?? "—"}</dd>
        </div>
      ))}
    </dl>
  );
}

export function JsonView({ value }: { value: unknown }) {
  return <pre className="json">{JSON.stringify(value, null, 2)}</pre>;
}

export function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-label={title}>
        <div className="card-head">
          <h2>{title}</h2>
          <button className="ghost" onClick={onClose} aria-label="Закрыть">
            ✕
          </button>
        </div>
        {children}
      </div>
    </div>
  );
}

export function L({ to, children }: { to: string; children: ReactNode }) {
  return <Link to={to}>{children}</Link>;
}

export function Stat({ label, value, sub, toneName }: { label: string; value: ReactNode; sub?: ReactNode; toneName?: string }) {
  return (
    <div className={"stat " + (toneName ?? "")}>
      <div className="stat-label">{label}</div>
      <div className="stat-value">{value}</div>
      {sub && <div className="stat-sub">{sub}</div>}
    </div>
  );
}

export function Meter({ value, max, warnAt = 0.7, dangerAt = 0.9 }: { value: number; max: number; warnAt?: number; dangerAt?: number }) {
  const r = max > 0 ? Math.min(value / max, 1) : 0;
  const cls = r >= dangerAt ? "danger" : r >= warnAt ? "warn" : "";
  return (
    <div className="meter" role="meter" aria-valuenow={Math.round(r * 100)} aria-valuemin={0} aria-valuemax={100}>
      <div className={"meter-fill " + cls} style={{ width: `${r * 100}%` }} />
    </div>
  );
}
