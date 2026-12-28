import { useEffect, useState } from "react";
import { api } from "../api";
import { registerLabels } from "../labels";
import { Select, useLoad } from "../ui";

export const TASK_STATUSES = ["PENDING", "BACKLOG", "READY", "IN_PROGRESS", "WAITING_FOR_USER", "AI_REVIEW", "HUMAN_REVIEW", "BLOCKED", "DONE", "CANCELLED"];
export const TASK_TYPES = ["BUG", "FEATURE", "IMPROVEMENT", "TECHNICAL_DEBT", "REFACTOR", "DEVOPS", "INVESTIGATION", "DOCUMENTATION", "MAINTENANCE"];
export const PRIORITIES = ["P1", "P2", "P3", "P4"];
export const SPEC_STATUSES = ["DRAFT", "ANALYSIS", "CLARIFICATION", "INTERNAL_REVIEW", "PENDING_CUSTOMER_APPROVAL", "CHANGES_REQUESTED", "APPROVED", "REJECTED", "SUPERSEDED"];
export const SPEC_TYPES = ["BUG", "FEATURE", "IMPROVEMENT", "GENERAL", "POST_INCIDENT"];
export const REQUEST_TYPES = ["BUG", "FEATURE", "IMPROVEMENT", "GENERAL"];
export const REQUEST_STATUSES = ["NEW", "ANALYZING", "CLARIFICATION", "CONVERTED", "DUPLICATE", "REJECTED"];
export const BUSINESS_PRIORITIES = ["LOW", "MEDIUM", "HIGH", "CRITICAL"];
export const REQUIREMENT_KINDS = ["FUNCTIONAL", "NON_FUNCTIONAL", "BUSINESS_RULE", "CONSTRAINT"];
export const REQUIREMENT_STATUSES = ["DRAFT", "NEEDS_CLARIFICATION", "CONFIRMED", "CONFLICT", "OBSOLETE"];
export const INVESTIGATION_TYPES = ["INCIDENT", "BUG_INVESTIGATION", "INTEGRATION_FAILURE", "DATA_MISMATCH", "WORKFLOW_FAILURE", "USER_ACTION_REVIEW", "API_FAILURE", "HISTORICAL_CASE"];
export const INVESTIGATION_STATUSES = ["CREATED", "WAITING_FOR_ACCESS", "COLLECTING_DATA", "DATA_COLLECTION_COMPLETED", "ANALYZING", "WAITING_FOR_ADDITIONAL_DATA", "REPORT_READY", "ROOT_CAUSE_CONFIRMED", "ROOT_CAUSE_NOT_CONFIRMED", "CLOSED", "FAILED"];
export const KNOWLEDGE_TYPES = ["ARCHITECTURE", "BUSINESS_RULES", "DATABASE", "API", "INTEGRATIONS", "DEPLOYMENT", "TECHNICAL_DECISIONS", "KNOWN_ISSUES", "TECHNICAL_DEBT", "SPECIFICATIONS", "INCIDENT_HISTORY", "CHANGE_HISTORY"];
export const CHANGE_TYPES = ["CODE_CHANGE", "DATABASE_CHANGE", "API_CHANGE", "CONFIGURATION_CHANGE", "DEVOPS_CHANGE", "DOCUMENTATION_CHANGE", "REFACTOR"];
export const RISK_LEVELS = ["LOW", "MEDIUM", "HIGH", "CRITICAL"];
export const CHANGE_TRANSITIONS: Record<string, string[]> = {
  PROPOSED: ["REJECTED", "COMPLETED", "FAILED"],
  APPROVED: ["EXECUTING", "COMPLETED", "FAILED", "PARTIALLY_COMPLETED"],
  EXECUTING: ["COMPLETED", "FAILED", "PARTIALLY_COMPLETED"],
  COMPLETED: ["REVERTED"],
  FAILED: ["REVERTED", "PROPOSED"],
  PARTIALLY_COMPLETED: ["REVERTED", "COMPLETED"],
};
export const EXECUTION_POLICIES = ["SELF_SERVICE", "AI_PREPARE", "AI_EXECUTE", "BLOCKED"];

/** Projects visible to the current user (cached per mount). */
export function useProjects() {
  return useLoad(() => api.get<{ items: any[] }>("/projects").then((r) => r.items ?? []), []);
}

/** Roles from the server. Their names are registered for label(), so badges show them too. */
export function useRoles() {
  return useLoad(
    () =>
      api.get<{ items: any[] }>("/roles").then((r) => {
        const items = r.items ?? [];
        registerLabels(Object.fromEntries(items.map((x) => [x.code, x.name])));
        return items;
      }),
    [],
  );
}

/** Roles that can be chosen; `current` stays in the list even when it was removed. */
export function roleOptions(roles?: any[], current?: string) {
  return (roles ?? []).filter((r) => r.code !== "OWNER" && (!r.archived_at || r.code === current)).map((r) => ({ value: r.code, label: r.name }));
}

/** A project picker; remembers the last choice in localStorage. */
export function ProjectPicker({ value, onChange, allowAll = true }: { value: string; onChange: (v: string) => void; allowAll?: boolean }) {
  const projects = useProjects();
  const items = projects.data ?? [];
  useEffect(() => {
    if (!allowAll && !value && items.length > 0) onChange(localStorage.getItem("pam.project") || items[0].id);
  }, [allowAll, value, items, onChange]);
  return (
    <Select
      value={value}
      onChange={(v) => {
        if (v) localStorage.setItem("pam.project", v);
        onChange(v);
      }}
      placeholder={allowAll ? "Все проекты" : undefined}
      options={items.map((p: any) => ({ value: p.id, label: `${p.key} — ${p.name}` }))}
    />
  );
}

/** useProjectParam keeps a selected project id in state, defaulting to the last used one. */
export function useSelectedProject(required = false) {
  const [pid, setPid] = useState<string>(required ? localStorage.getItem("pam.project") ?? "" : "");
  return [pid, setPid] as const;
}

export function download(path: string) {
  window.open("/api/v1" + path, "_blank", "noopener");
}

export const lines = (s: string) =>
  s
    .split("\n")
    .map((x) => x.trim())
    .filter(Boolean);
