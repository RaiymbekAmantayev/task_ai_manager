import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";
import { api, setCsrf, setUnauthorizedHandler } from "./api";

export interface Me {
  user: { id: string; display_name: string; role: string; telegram_id: number | null; timezone: string };
  csrf_token: string;
  global_permissions: string[];
  project_permissions: Record<string, string[]>;
  is_owner: boolean;
}

interface AuthState {
  me: Me | null;
  loading: boolean;
  refresh: () => Promise<void>;
  logout: () => Promise<void>;
  can: (perm: string, projectId?: string) => boolean;
}

const Ctx = createContext<AuthState>(null as unknown as AuthState);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);

  const refresh = useCallback(async () => {
    try {
      const m = await api.get<Me>("/auth/me");
      setCsrf(m.csrf_token);
      setMe(m);
    } catch {
      setMe(null);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => setMe(null));
    refresh();
  }, [refresh]);

  const logout = async () => {
    try {
      await api.post("/auth/logout");
    } finally {
      setMe(null);
      setCsrf("");
    }
  };

  const can = (perm: string, projectId?: string) => {
    if (!me) return false;
    if (me.global_permissions.includes(perm)) return true;
    if (projectId) return (me.project_permissions[projectId] ?? []).includes(perm);
    return Object.values(me.project_permissions).some((p) => p.includes(perm));
  };

  return <Ctx.Provider value={{ me, loading, refresh, logout, can }}>{children}</Ctx.Provider>;
}

export const useAuth = () => useContext(Ctx);
