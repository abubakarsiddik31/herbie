import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Navigate } from "react-router";
import { toast } from "sonner";
import { ApiError, apiFetch } from "@/lib/api";
import type { AdminProvider, AdminQuotas, BudgetCaps } from "@/lib/types";
import { useAuth } from "@/stores/auth";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

const providersKey = ["admin", "providers"] as const;
const quotasKey = ["admin", "quotas"] as const;

const errMsg = (e: unknown) => (e instanceof ApiError ? e.message : "Request failed");

const SOURCE_LABEL = { admin: "Stored key", env: "Environment key", none: "No key" } as const;

function ProviderRow({ p }: { p: AdminProvider }) {
  const qc = useQueryClient();
  const [key, setKey] = useState("");
  const done = () => qc.invalidateQueries({ queryKey: providersKey });
  const update = useMutation({
    mutationFn: (body: { enabled?: boolean; apiKey?: string }) =>
      apiFetch(`/api/admin/providers/${p.provider}`, { method: "PUT", json: body }),
    onSuccess: () => { setKey(""); toast.success("Provider updated"); void done(); },
    onError: (e) => toast.error(errMsg(e)),
  });
  const clear = useMutation({
    mutationFn: () => apiFetch(`/api/admin/providers/${p.provider}/key`, { method: "DELETE" }),
    onSuccess: () => { toast.success("Stored key removed"); void done(); },
    onError: (e) => toast.error(errMsg(e)),
  });
  return (
    <li className="space-y-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <p className="text-sm font-medium capitalize">{p.provider}</p>
          <p className="text-xs text-muted-foreground">
            {SOURCE_LABEL[p.keySource]} · {p.enabled ? "enabled" : "disabled"} · {p.available ? "serving" : "unavailable"} · {p.models} models
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={update.isPending}
          onClick={() => update.mutate({ enabled: !p.enabled })}
          aria-label={`${p.enabled ? "Disable" : "Enable"} ${p.provider}`}
        >
          {p.enabled ? "Disable" : "Enable"}
        </Button>
      </div>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => { e.preventDefault(); if (key.trim()) update.mutate({ apiKey: key.trim() }); }}
      >
        <Input
          type="password"
          autoComplete="off"
          className="max-w-sm"
          placeholder="New API key (write-only)"
          aria-label={`API key for ${p.provider}`}
          value={key}
          onChange={(e) => setKey(e.target.value)}
        />
        <Button type="submit" size="sm" disabled={update.isPending || !key.trim()}>Save key</Button>
        {p.keySource === "admin" && (
          <Button type="button" size="sm" variant="outline" disabled={clear.isPending} onClick={() => clear.mutate()}
            aria-label={`Remove stored key for ${p.provider}`}>
            Remove stored key
          </Button>
        )}
      </form>
    </li>
  );
}

type Draft = Record<keyof BudgetCaps, string>;
const FIELDS: { key: keyof BudgetCaps; label: string; step: string }[] = [
  { key: "dailyTokens", label: "Daily tokens", step: "1" },
  { key: "monthlyTokens", label: "Monthly tokens", step: "1" },
  { key: "dailyUsd", label: "Daily USD", step: "0.01" },
  { key: "monthlyUsd", label: "Monthly USD", step: "0.01" },
];
const str = (v: number | null) => (v == null ? "" : String(v));

function QuotasForm({ q }: { q: AdminQuotas }) {
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Draft>({
    dailyTokens: str(q.defaults.dailyTokens), monthlyTokens: str(q.defaults.monthlyTokens),
    dailyUsd: str(q.defaults.dailyUsd), monthlyUsd: str(q.defaults.monthlyUsd),
  });
  const save = useMutation({
    mutationFn: () => {
      const n = (s: string) => (s.trim() === "" ? null : Number(s));
      const body: BudgetCaps = {
        dailyTokens: n(draft.dailyTokens), monthlyTokens: n(draft.monthlyTokens),
        dailyUsd: n(draft.dailyUsd), monthlyUsd: n(draft.monthlyUsd),
      };
      return apiFetch("/api/admin/quotas", { method: "PUT", json: body });
    },
    onSuccess: () => { toast.success("Default quotas saved"); void qc.invalidateQueries({ queryKey: quotasKey }); },
    onError: (e) => toast.error(errMsg(e)),
  });
  return (
    <form
      className="grid grid-cols-2 gap-3 rounded-lg border p-4 md:grid-cols-4"
      onSubmit={(e) => { e.preventDefault(); save.mutate(); }}
    >
      {FIELDS.map((f) => (
        <label key={f.key} className="space-y-1 text-xs">
          <span className="text-muted-foreground">{f.label}</span>
          <Input
            type="number"
            min={0}
            step={f.step}
            placeholder={String(q.environment[f.key])}
            aria-label={`Default ${f.label}`}
            value={draft[f.key]}
            onChange={(e) => setDraft({ ...draft, [f.key]: e.target.value })}
          />
        </label>
      ))}
      <div className="col-span-2 flex items-center gap-3 md:col-span-4">
        <Button type="submit" size="sm" disabled={save.isPending}>Save defaults</Button>
        <span className="text-xs text-muted-foreground">
          Blank falls back to the environment value shown; 0 means unlimited. Per-user overrides still win.
        </span>
      </div>
    </form>
  );
}

export function AdminProvidersPage() {
  const me = useAuth((s) => s.user);
  const enabled = me?.role === "admin";
  const providers = useQuery({
    queryKey: providersKey,
    queryFn: () => apiFetch<{ providers: AdminProvider[] }>("/api/admin/providers"),
    enabled,
  });
  const quotas = useQuery({
    queryKey: quotasKey,
    queryFn: () => apiFetch<AdminQuotas>("/api/admin/quotas"),
    enabled,
  });
  if (!enabled) return <Navigate to="/chat" replace />;
  return (
    <div className="mx-auto w-full max-w-4xl space-y-6 overflow-y-auto p-6">
      <section className="space-y-3">
        <h1 className="text-lg font-semibold">Providers</h1>
        <p className="text-xs text-muted-foreground">
          Keys are encrypted at rest and never shown again. The environment key stays the fallback.
        </p>
        {providers.isLoading && <p className="text-sm text-muted-foreground">Loading…</p>}
        <ul className="space-y-3">
          {providers.data?.providers.map((p) => (
            <ProviderRow key={`${p.provider}:${p.keySource}:${p.enabled}`} p={p} />
          ))}
        </ul>
      </section>
      <section className="space-y-3">
        <h2 className="text-lg font-semibold">Default quotas</h2>
        {quotas.data && <QuotasForm key={JSON.stringify(quotas.data.defaults)} q={quotas.data} />}
      </section>
    </div>
  );
}
