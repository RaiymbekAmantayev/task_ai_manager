import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api";
import { useAuth } from "../auth";
import { ErrorBox, Field, useAction } from "../ui";

export function LoginPage() {
  const [telegram, setTelegram] = useState("");
  const [code, setCode] = useState("");
  const [step, setStep] = useState<"id" | "code">("id");
  const { refresh } = useAuth();
  const nav = useNavigate();
  const [params] = useSearchParams();
  const act = useAction();

  const requestCode = async (e: React.FormEvent) => {
    e.preventDefault();
    const r = await act.run(() => api.post("/auth/login/request-code", { telegram }));
    if (r !== undefined || !act.error) setStep("code");
  };
  const verify = async (e: React.FormEvent) => {
    e.preventDefault();
    const r = await act.run(() => api.post("/auth/login/verify", { telegram, code }));
    if (r) {
      await refresh();
      nav("/");
    }
  };

  return (
    <div className="center-screen">
      <div className="card login-card">
        <h1>Вход</h1>
        <p className="muted">Personal AI Development Manager</p>
        {params.get("error") === "link_expired" && <div className="alert warn">Ссылка для входа недействительна или истекла. Запросите новую командой /login в боте.</div>}
        <ErrorBox error={act.error} />
        {step === "id" ? (
          <form onSubmit={requestCode}>
            <Field label="Telegram username или ID" hint="Код придёт в Telegram от бота системы.">
              <input value={telegram} onChange={(e) => setTelegram(e.target.value)} placeholder="@username или 123456789" autoFocus required />
            </Field>
            <button disabled={act.busy || !telegram.trim()}>Получить код</button>
          </form>
        ) : (
          <form onSubmit={verify}>
            <div className="alert info">Если вы зарегистрированы, бот отправил вам 6-значный код (действует 5 минут).</div>
            <Field label="Код из Telegram">
              <input value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" autoFocus required />
            </Field>
            <div className="actions">
              <button disabled={act.busy || code.length !== 6}>Войти</button>
              <button type="button" className="secondary" onClick={() => setStep("id")}>
                Назад
              </button>
            </div>
          </form>
        )}
        <p className="muted small" style={{ marginTop: 16 }}>
          Другой способ: отправьте боту команду <span className="mono">/login</span> — он пришлёт одноразовую ссылку.
        </p>
      </div>
    </div>
  );
}
