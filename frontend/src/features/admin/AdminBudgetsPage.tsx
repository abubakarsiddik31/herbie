import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Navigate } from "react-router";
import { toast } from "sonner";
import { ApiError, apiFetch } from "@/lib/api";
import type { AdminUser, AdminUserUsageRow, BudgetCaps } from "@/lib/types";
import { useAuth } from "@/stores/auth";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

const usersKey = ["admin", "users"] as const;

type Draft = Record<keyof BudgetCaps, string>;

const FIELDS: { key: keyof BudgetCaps; label: string; step: string }[] = [
  { key: "dailyTokens", label: "Daily tokens", step: "1" },
  { key: "monthlyTokens", label: "Monthly tokens", step: "1" },
  { key: "dailyUsd", label: "Daily USD", step: "0.01" },
  { key: "monthlyUsd", label: "Monthly USD", step: "0.01" },
];

const toDraft = (c: BudgetCaps): Draft => ({
  dailyTokens: c.dailyTokens == null ? "" : String(c.dailyTokens),
  monthlyTokens: c.monthlyTokens == null ? "" : String(c.monthlyTokens),
  dailyUsd: c.dailyUsd == null ? "" : String(c.dailyUsd),
  monthlyUsd: c.monthlyUsd == null ? "" : String(c.monthlyUsd),
});

// Empty input inherits the default (null); 0 is explicitly unlimited.
const fromDraft = (d: Draft): BudgetCaps => {
  const n = (s: string) => (s.trim() === "" ? null : Number(s));
  return {
    dailyTokens: n(d.dailyTokens), monthlyTokens: n(d.monthlyTokens),
    dailyUsd: n(d.dailyUsd), monthlyUsd: n(d.monthlyUsd),
  };
};

function errMsg(e: unknown) {
  return e instanceof ApiError ? e.message : "Request failed";
}

function UsagePanel({ userId }: { userId: string }) {
  const { data, isLoading } = useQuery({
    queryKey: ["admin", "usage", userId],
    queryFn: () => apiFetch<{ totals: AdminUserUsageRow[] }>(`/api/admin/users/${userId}/usage?days=30`),
  });
  if (isLoading) return <p className="text-xs text-muted-foreground">Loading usage…</p>;
  if (!data?.totals.length) return <p className="text-xs text-muted-foreground">No usage in the last 30 days.</p>;
  return (
    <table className="w-full text-xs">
      <thead className="text-left text-muted-foreground">
        <tr><th>Kind</th><th>Model</th><th>Requests</th><th>Tokens</th><th>Cost</th></tr>
      </thead>
      <tbody>
        {data.totals.map((r) => (
          <tr key={`${r.kind}:${r.model}`}>
            <td>{r.kind}</td><td>{r.model}</td><td>{r.requests}</td>
            <td>{(r.inputTokens + r.outputTokens).toLocaleString()}</td><td>${r.costUsd.toFixed(4)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function UserRow({ user, self }: { user: AdminUser; self: boolean }) {
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Draft>(toDraft(user.budget.limits));
  const done = () => qc.invalidateQueries({ queryKey: usersKey });

  const save = useMutation({
    mutationFn: () => apiFetch(`/api/admin/users/${user.id}/budget`, { method: "PUT", json: fromDraft(draft) }),
    onSuccess: () => { toast.success("Caps saved"); void done(); },
    onError: (e) => toast.error(errMsg(e)),
  });
  const toggle = useMutation({
    mutationFn: () =>
      apiFetch(`/api/admin/users/${user.id}/${user.suspended ? "unsuspend" : "suspend"}`, { method: "POST", json: {} }),
    onSuccess: () => { toast.success(user.suspended ? "User unsuspended" : "User suspended"); void done(); },
    onError: (e) => toast.error(errMsg(e)),
  });

  const [showUsage, setShowUsage] = useState(false);
  const role = useMutation({
    mutationFn: () =>
      apiFetch(`/api/admin/users/${user.id}/role`, { method: "PATCH", json: { role: user.role === "admin" ? "user" : "admin" } }),
    onSuccess: () => { toast.success("Role updated"); void done(); },
    onError: (e) => toast.error(errMsg(e)),
  });

  const locked = self || user.role === "admin";
  return (
    <li className="space-y-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <p className="text-sm font-medium">{user.email}</p>
          <p className="text-xs text-muted-foreground">
            {user.role} · {user.suspended ? "suspended" : "active"} · state {user.budget.state}
          </p>
        </div>
        <div className="flex items-center gap-2">
        <Button size="sm" variant="outline" onClick={() => setShowUsage((v) => !v)} aria-label={`Usage for ${user.email}`}>
          {showUsage ? "Hide usage" : "Usage"}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={role.isPending || self}
          onClick={() => role.mutate()}
          aria-label={`${user.role === "admin" ? "Demote" : "Promote"} ${user.email}`}
        >
          {user.role === "admin" ? "Make user" : "Make admin"}
        </Button>
        <Button
          size="sm"
          variant={user.suspended ? "outline" : "destructive"}
          disabled={toggle.isPending || (!user.suspended && locked)}
          onClick={() => toggle.mutate()}
          aria-label={`${user.suspended ? "Unsuspend" : "Suspend"} ${user.email}`}
        >
          {user.suspended ? "Unsuspend" : "Suspend"}
        </Button>
        </div>
      </div>
      {showUsage && <UsagePanel userId={user.id} />}
      <form
        className="grid grid-cols-2 gap-3 md:grid-cols-4"
        onSubmit={(e) => { e.preventDefault(); save.mutate(); }}
      >
        {FIELDS.map((f) => (
          <label key={f.key} className="space-y-1 text-xs">
            <span className="text-muted-foreground">{f.label}</span>
            <Input
              type="number"
              min={0}
              step={f.step}
              placeholder="default"
              aria-label={`${f.label} for ${user.email}`}
              value={draft[f.key]}
              onChange={(e) => setDraft({ ...draft, [f.key]: e.target.value })}
            />
          </label>
        ))}
        <div className="col-span-2 flex items-center gap-3 md:col-span-4">
          <Button type="submit" size="sm" disabled={save.isPending}>Save caps</Button>
          <span className="text-xs text-muted-foreground">Blank inherits the default; 0 means unlimited.</span>
        </div>
      </form>
    </li>
  );
}

export function AdminBudgetsPage() {
  const me = useAuth((s) => s.user);
  const { data, isLoading } = useQuery({
    queryKey: usersKey,
    queryFn: () => apiFetch<{ users: AdminUser[] }>("/api/admin/users"),
    enabled: me?.role === "admin",
  });
  if (me?.role !== "admin") return <Navigate to="/chat" replace />;
  return (
    <div className="mx-auto w-full max-w-4xl space-y-4 overflow-y-auto p-6">
      <h1 className="text-lg font-semibold">User budgets</h1>
      {isLoading && <p className="text-sm text-muted-foreground">Loading…</p>}
      <ul className="space-y-3">
        {data?.users.map((u) => (
          <UserRow key={`${u.id}:${JSON.stringify(u.budget.limits)}:${u.suspended}`} user={u} self={u.id === me?.id} />
        ))}
      </ul>
    </div>
  );
}
