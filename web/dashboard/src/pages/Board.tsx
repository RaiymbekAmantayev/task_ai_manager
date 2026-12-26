import { useState } from "react";
import { api, fmtDate, type ApiError } from "../api";
import { Badge, ErrorBox, L, Modal, useAction } from "../ui";
import { label } from "../labels";

// A board in the style of Trello. A column may hold several task states; dropping a card moves it to
// the column's first state.
const COLUMNS = [
  { title: "Новые", statuses: ["PENDING", "BACKLOG"] },
  { title: "Готовы к работе", statuses: ["READY"] },
  { title: "В работе", statuses: ["IN_PROGRESS", "WAITING_FOR_USER"] },
  { title: "На проверке", statuses: ["HUMAN_REVIEW", "AI_REVIEW"] },
  { title: "Заблокированы", statuses: ["BLOCKED"] },
  { title: "Готово", statuses: ["DONE"] },
];

// The same rules as the server (internal/tasks/domain.go), without the states a drag never passes
// through. A card dragged further than one step walks through the states in between.
const NEXT: Record<string, string[]> = {
  PENDING: ["BACKLOG", "READY", "BLOCKED"],
  BACKLOG: ["PENDING", "READY", "BLOCKED"],
  READY: ["BACKLOG", "IN_PROGRESS", "BLOCKED"],
  IN_PROGRESS: ["READY", "HUMAN_REVIEW", "BLOCKED"],
  WAITING_FOR_USER: ["IN_PROGRESS", "BLOCKED"],
  AI_REVIEW: ["IN_PROGRESS", "HUMAN_REVIEW", "BLOCKED"],
  HUMAN_REVIEW: ["IN_PROGRESS", "DONE", "BLOCKED"],
};

/** path lists the states to go through from a task's state to `to`, or null when it cannot get there. */
function path(task: any, to: string): string[] | null {
  const start: string = task.status;
  if (to === "BLOCKED") return NEXT[start]?.includes("BLOCKED") ? ["BLOCKED"] : null;
  const queue: string[][] = start === "BLOCKED" && task.status_before_block ? [[task.status_before_block]] : [[]];
  const seen = new Set<string>();
  while (queue.length) {
    const steps = queue.shift()!;
    const at = steps.length ? steps[steps.length - 1] : start;
    if (at === to) return steps;
    for (const n of NEXT[at] ?? []) {
      if (n === "BLOCKED" || seen.has(n)) continue;
      seen.add(n);
      queue.push([...steps, n]);
    }
  }
  return null;
}

export function Board({ tasks, onChange }: { tasks: any[]; onChange: () => void }) {
  const [drag, setDrag] = useState<any>(null);
  const [over, setOver] = useState("");
  const [block, setBlock] = useState<{ task: any; reason: string } | null>(null);
  const act = useAction();

  const move = async (task: any, steps: string[], reason = "") => {
    await act.run(async () => {
      try {
        for (const to of steps) await api.post(`/tasks/${task.id}/transitions`, { to, reason });
      } catch (e) {
        if ((e as ApiError).code !== "spec_not_approved") throw e;
        throw new Error(`${task.key}: задачу типа «${label(task.type)}» нельзя взять в работу без ТЗ, утверждённого заказчиком. Откройте задачу, чтобы привязать ТЗ.`);
      }
    });
    onChange(); // also after a refusal: some steps may have been made
  };

  const drop = (column: (typeof COLUMNS)[number]) => {
    const task = drag;
    setDrag(null);
    setOver("");
    if (!task || column.statuses.includes(task.status)) return;
    const steps = path(task, column.statuses[0]);
    if (!steps) {
      act.setError(new Error(`${task.key}: из «${label(task.status)}» нельзя перенести в «${column.title}»`));
      return;
    }
    if (column.statuses[0] === "BLOCKED") setBlock({ task, reason: "" });
    else move(task, steps);
  };

  return (
    <>
      <ErrorBox error={act.error} />
      <div className="board">
        {COLUMNS.map((column) => {
          const cards = tasks.filter((t) => column.statuses.includes(t.status));
          return (
            <div
              key={column.title}
              className={"board-col" + (over === column.title ? " over" : "")}
              onDragOver={(e) => {
                e.preventDefault();
                setOver(column.title);
              }}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node)) setOver("");
              }}
              onDrop={(e) => {
                e.preventDefault();
                drop(column);
              }}
            >
              <div className="board-head">
                {column.title} <span className="muted">{cards.length}</span>
              </div>
              <div className="board-cards">
                {cards.map((t) => (
                  <L key={t.id} to={`/tasks/${t.id}`}>
                    <div
                      className={`board-card ${t.priority}`}
                      draggable={t.status !== "DONE" && !act.busy}
                      onDragStart={(e) => {
                        e.dataTransfer.setData("text/plain", t.key); // Firefox needs data to start a drag
                        setDrag(t);
                      }}
                      onDragEnd={() => {
                        setDrag(null);
                        setOver("");
                      }}
                    >
                      <div className="board-title">{t.title}</div>
                      <div className="board-meta">
                        <span className="muted">{t.key}</span>
                        <Badge value={t.priority} />
                        {t.status !== column.statuses[0] && <Badge value={t.status} />}
                        {t.spec_required && !t.spec_approved && <span className="muted" title="Нужно утверждённое заказчиком ТЗ">📄 нужно ТЗ</span>}
                      </div>
                      <div className="board-meta muted">
                        <span>{label(t.type)}</span>
                        <span>{t.assignee_name ?? "без исполнителя"}</span>
                        <span>{fmtDate(t.updated_at)}</span>
                      </div>
                    </div>
                  </L>
                ))}
              </div>
            </div>
          );
        })}
      </div>
      {block && (
        <Modal title={`Заблокировать ${block.task.key}`} onClose={() => setBlock(null)}>
          <textarea placeholder="Что мешает?" value={block.reason} onChange={(e) => setBlock({ ...block, reason: e.target.value })} />
          <button
            disabled={!block.reason.trim()}
            onClick={() => {
              move(block.task, ["BLOCKED"], block.reason);
              setBlock(null);
            }}
          >
            Заблокировать
          </button>
        </Modal>
      )}
    </>
  );
}
