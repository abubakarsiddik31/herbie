import { useState } from "react";
import { toast } from "sonner";
import { Sidebar, Sliders } from "lucide-react";
import { ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { useSidebar } from "@/components/layout/SidebarContext";
import { useProfile, useUpdateProfile } from "@/features/profile/useProfile";
import {
  useDeleteProviderKey,
  useProviderKeys,
  useSetProviderKey,
  useTestProviderKey,
} from "@/features/profile/useProviderKeys";
import { MemoriesSection } from "@/features/memories/MemoriesSection";
import { VoiceSettingsCard } from "@/features/voice/VoiceSettingsCard";

export const MAX_INSTRUCTIONS_CHARS = 4000;

export function PreferencesPage() {
  const { toggleSidebar, setMobileOpen } = useSidebar();
  const { data, isLoading, isError, refetch, isFetching } = useProfile();
  const update = useUpdateProfile();
  const [draft, setDraft] = useState<string | null>(null);
  const [genDraft, setGenDraft] = useState<{
    topP: number | null;
    maxOutputTokens: number;
    reasoning: "low" | "medium" | "high" | "";
  } | null>(null);
  const providerKeys = useProviderKeys();
  const setProviderKey = useSetProviderKey();
  const deleteProviderKey = useDeleteProviderKey();
  const testProviderKey = useTestProviderKey();
  const [keyDrafts, setKeyDrafts] = useState<Record<string, string>>({});


  const currentDraft = draft !== null ? draft : (data?.defaultInstructions ?? "");
  const dirty = draft !== null && data !== undefined && draft !== data.defaultInstructions;
  const tooLong = currentDraft.length > MAX_INSTRUCTIONS_CHARS;
  const gen = genDraft ?? {
    topP: data?.defaultTopP ?? null,
    maxOutputTokens: data?.defaultMaxOutputTokens ?? 0,
    reasoning: data?.defaultReasoning ?? "",
  };
  const genDirty =
    data !== undefined &&
    (gen.topP !== (data.defaultTopP ?? null) ||
      gen.maxOutputTokens !== (data.defaultMaxOutputTokens ?? 0) ||
      gen.reasoning !== (data.defaultReasoning ?? ""));

  function saveInstructions() {
    if (draft === null) return;
    update.mutate(draft, {
      onSuccess: () => toast.success("Preferences saved"),
      onError: (err) =>
        toast.error(err instanceof ApiError ? err.message : "Failed to save preferences"),
    });
  }

  return (
    <div className="flex h-full flex-col bg-background">
      <header className="flex items-center justify-between gap-2 border-b border-border/60 px-4 py-2 bg-background/80 backdrop-blur-xs z-10 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={() => {
              if (window.innerWidth < 768) {
                setMobileOpen(true);
              } else {
                toggleSidebar();
              }
            }}
            aria-label="Toggle sidebar"
            title="Toggle sidebar (⌘B)"
            className="text-muted-foreground hover:text-foreground"
          >
            <Sidebar className="size-4" />
          </Button>
          <div className="flex items-center gap-2">
            <Sliders className="size-4 text-muted-foreground" />
            <h1 className="text-sm font-semibold tracking-tight">Preferences</h1>
          </div>
        </div>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-2xl space-y-6 p-6">

      {isLoading && <Skeleton className="h-64 w-full" />}

      {isError && (
        <div className="flex items-center gap-3">
          <p className="text-destructive text-sm">Failed to load preferences.</p>
          <Button variant="outline" size="sm" onClick={() => void refetch()} disabled={isFetching}>
            Retry
          </Button>
        </div>
      )}

      {data && (
        <Card>
          <CardHeader>
            <CardTitle>Custom instructions</CardTitle>
            <CardDescription>
              Applied to every conversation before its own system prompt, which wins ties.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <textarea
              value={currentDraft}
              onChange={(e) => setDraft(e.target.value)}
              rows={8}
              maxLength={MAX_INSTRUCTIONS_CHARS + 100}
              placeholder="e.g. Always answer concisely. Prefer TypeScript examples."
              aria-label="Custom instructions"
              className="min-h-40 w-full rounded-md border border-input bg-transparent p-3 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
            />
            <div className="flex items-center justify-between">
              <p className={tooLong ? "text-destructive text-xs" : "text-muted-foreground text-xs"}>
                {`${currentDraft.length} / ${MAX_INSTRUCTIONS_CHARS}`}
              </p>
              <Button size="sm" variant="brand" disabled={!dirty || tooLong || update.isPending} onClick={saveInstructions}>
                {update.isPending ? "Saving…" : "Save"}
              </Button>
            </div>
          </CardContent>
        </Card>
      )}

      {data && (
        <Card>
          <CardHeader>
            <CardTitle>Generation defaults</CardTitle>
            <CardDescription>
              Fallbacks for conversations and projects that do not set their own sampling controls.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-1.5">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium">Top P</span>
                <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <input
                    type="checkbox"
                    checked={gen.topP === null}
                    onChange={(e) => setGenDraft({ ...gen, topP: e.target.checked ? null : 0.9 })}
                    className="size-3.5 accent-[var(--primary)]"
                  />
                  Provider default
                </label>
              </div>
              <input
                type="range"
                min={0}
                max={1}
                step={0.05}
                value={gen.topP ?? 0.9}
                disabled={gen.topP === null}
                onChange={(e) => setGenDraft({ ...gen, topP: Number(e.target.value) })}
                aria-label="Default top P"
                className="h-1.5 w-full accent-[var(--primary)] disabled:opacity-40"
              />
            </div>
            <div className="grid gap-1.5">
              <span className="text-xs font-medium">Max output tokens</span>
              <input
                type="number"
                min={0}
                max={200000}
                step={256}
                value={gen.maxOutputTokens}
                onChange={(e) => setGenDraft({ ...gen, maxOutputTokens: Math.max(0, Number(e.target.value) || 0) })}
                placeholder="Provider default"
                aria-label="Default max output tokens"
                className="h-9 rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
              />
            </div>
            <div className="grid gap-1.5">
              <span className="text-xs font-medium">Reasoning effort</span>
              <select
                value={gen.reasoning}
                onChange={(e) => setGenDraft({ ...gen, reasoning: e.target.value as typeof gen.reasoning })}
                aria-label="Default reasoning effort"
                className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
              >
                <option value="">Provider default</option>
                <option value="low">Low</option>
                <option value="medium">Medium</option>
                <option value="high">High</option>
              </select>
            </div>
            <div className="flex justify-end">
              <Button
                size="sm"
                variant="brand"
                disabled={!genDirty || update.isPending}
                onClick={() =>
                  update.mutate(
                    {
                      topP: gen.topP,
                      clearTopP: gen.topP === null,
                      maxOutputTokens: gen.maxOutputTokens,
                      reasoning: gen.reasoning,
                    },
                    {
                      onSuccess: () => {
                        setGenDraft(null);
                        toast.success("Generation defaults saved");
                      },
                      onError: (err) =>
                        toast.error(err instanceof ApiError ? err.message : "Failed to save defaults"),
                    },
                  )
                }
              >
                Save defaults
              </Button>
            </div>
          </CardContent>
        </Card>
      )}

      {providerKeys.data?.allowUserKeys && (
        <Card>
          <CardHeader>
            <CardTitle>Model provider keys</CardTitle>
            <CardDescription>
              Your own keys override the server keys for your runs. Keys are encrypted and never shown again.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {providerKeys.data.providers.map((row) => {
              const label =
                row.provider === "gemini" ? "Google Gemini" : row.provider === "openai" ? "OpenAI" : "Anthropic";
              return (
                <div key={row.provider} className="space-y-2 rounded-lg border border-border/60 p-3">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-medium">{label}</span>
                    <span className={row.configured ? "text-[11px] text-emerald-600" : "text-[11px] text-muted-foreground"}>
                      {row.configured ? "Configured" : "Not configured"}
                    </span>
                  </div>
                  <div className="flex gap-2">
                    <input
                      type="password"
                      value={keyDrafts[row.provider] ?? ""}
                      onChange={(e) => setKeyDrafts((prev) => ({ ...prev, [row.provider]: e.target.value }))}
                      placeholder={row.configured ? "Replace key…" : "Paste API key"}
                      aria-label={`${label} API key`}
                      className="h-8 flex-1 rounded-md border border-input bg-transparent px-2.5 text-xs outline-none"
                    />
                    <Button
                      size="sm"
                      variant="outline"
                      aria-label={`Save ${label} key`}
                      disabled={!keyDrafts[row.provider]?.trim() || setProviderKey.isPending}
                      onClick={() =>
                        setProviderKey.mutate(
                          { provider: row.provider, apiKey: keyDrafts[row.provider].trim() },
                          {
                            onSuccess: () => {
                              setKeyDrafts((prev) => ({ ...prev, [row.provider]: "" }));
                              toast.success(`${label} key saved`);
                            },
                            onError: (err) =>
                              toast.error(err instanceof ApiError ? err.message : "Failed to save key"),
                          },
                        )
                      }
                    >
                      Save
                    </Button>
                    {row.configured && (
                      <>
                        <Button
                          size="sm"
                          variant="outline"
                          aria-label={`Test ${label} key`}
                          disabled={testProviderKey.isPending}
                          onClick={() =>
                            testProviderKey.mutate(row.provider, {
                              onSuccess: () => toast.success(`${label} key works`),
                              onError: (err) =>
                                toast.error(err instanceof ApiError ? err.message : "Key test failed"),
                            })
                          }
                        >
                          Test
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={`Remove ${label} key`}
                          className="text-destructive"
                          disabled={deleteProviderKey.isPending}
                          onClick={() =>
                            deleteProviderKey.mutate(row.provider, {
                              onSuccess: () => toast.success(`${label} key removed`),
                            })
                          }
                        >
                          Remove
                        </Button>
                      </>
                    )}
                  </div>
                </div>
              );
            })}
          </CardContent>
        </Card>
      )}

      <VoiceSettingsCard />

      {/* Cross-chat Memory Section */}
      <Card>
        <CardContent className="pt-0">
          <MemoriesSection />
        </CardContent>
      </Card>
        </div>
      </div>
    </div>
  );
}
