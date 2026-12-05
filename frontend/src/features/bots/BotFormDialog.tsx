import { useEffect, useState } from "react";
import { toast } from "sonner";
import { ApiError } from "@/lib/api";
import type { Bot, BotNotifyOn, ModelsResponse } from "@/lib/types";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useModels } from "@/features/chat/useModels";
import { useCreateBot, useUpdateBot } from "@/features/bots/useBots";

export const BOT_COLORS = ["sage", "sky", "amber", "rose", "violet", "slate"] as const;

const PROVIDER_LABEL: Record<string, string> = {
  gemini: "Google Gemini",
  openai: "OpenAI",
  anthropic: "Anthropic",
  auto: "Auto",
};

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot?: Bot;
}

// BotFormDialog creates a new bot (no `bot`) or edits an existing one. The
// model list comes from the server catalog, so bots work with any provider.
export function BotFormDialog({ open, onOpenChange, bot }: Props) {
  const { data: models } = useModels();
  const createBot = useCreateBot();
  const updateBot = useUpdateBot(bot?.id ?? "");
  const saving = bot ? updateBot.isPending : createBot.isPending;

  const [name, setName] = useState("");
  const [emoji, setEmoji] = useState("🤖");
  const [color, setColor] = useState<string>("sage");
  const [instructions, setInstructions] = useState("");
  const [model, setModel] = useState("");
  const [topP, setTopP] = useState<number | null>(null);
  const [maxOutputTokens, setMaxOutputTokens] = useState(0);
  const [reasoning, setReasoning] = useState<"low" | "medium" | "high" | "">("");
  const [ragEnabled, setRagEnabled] = useState(true);
  const [budgetDaily, setBudgetDaily] = useState(0);
  const [budgetMonthly, setBudgetMonthly] = useState(0);
  const [maxRetries, setMaxRetries] = useState(2);
  const [notifyOn, setNotifyOn] = useState<BotNotifyOn>("failure");
  const [notifyEmail, setNotifyEmail] = useState(false);
  const [webhookUrl, setWebhookUrl] = useState("");

  // Re-seed the form each time the dialog opens so cancels never leak edits.
  useEffect(() => {
    if (open) {
      setName(bot?.name ?? "");
      setEmoji(bot?.emoji ?? "🤖");
      setColor(bot?.color ?? "sage");
      setInstructions(bot?.instructions ?? "");
      setModel(bot?.model ?? "");
      setTopP(bot?.topP ?? null);
      setMaxOutputTokens(bot?.maxOutputTokens ?? 0);
      setReasoning(bot?.reasoning ?? "");
      setRagEnabled(bot?.ragEnabled ?? true);
      setBudgetDaily(bot?.budgetDailyUsd ?? 0);
      setBudgetMonthly(bot?.budgetMonthlyUsd ?? 0);
      setMaxRetries(bot?.maxRetries ?? 2);
      setNotifyOn(bot?.notifyOn ?? "failure");
      setNotifyEmail(bot?.notifyEmail ?? false);
      setWebhookUrl(bot?.notifyWebhookUrl ?? "");
    }
  }, [open, bot]);

  const byProvider = new Map<string, ModelsResponse["models"]>();
  for (const m of models?.models ?? []) {
    const list = byProvider.get(m.provider) ?? [];
    list.push(m);
    byProvider.set(m.provider, list);
  }
  const effectiveModel = model || models?.default || "";
  const supportsReasoning = models?.models.find((m) => m.id === effectiveModel)?.capabilities?.reasoning !== false;

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    const body = {
      name: name.trim(),
      emoji: emoji.trim() || "🤖",
      color,
      instructions: instructions.trim(),
      model: effectiveModel,
      temperature: null,
      topP,
      maxOutputTokens,
      reasoning,
      ragEnabled,
      budgetDailyUsd: budgetDaily,
      budgetMonthlyUsd: budgetMonthly,
      maxRetries,
      notifyOn,
      notifyEmail,
      notifyWebhookUrl: webhookUrl.trim(),
    };
    const opts = {
      onSuccess: () => {
        onOpenChange(false);
        toast.success(bot ? "Bot updated" : "Bot created");
      },
      onError: (err: unknown) =>
        toast.error(err instanceof ApiError ? err.message : bot ? "Failed to update bot" : "Failed to create bot"),
    };
    if (bot) updateBot.mutate(body, opts);
    else createBot.mutate(body, opts);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="max-h-[90vh] overflow-y-auto sm:max-w-md">
        <form onSubmit={handleSubmit}>
          <DialogHeader>
            <DialogTitle>{bot ? "Edit bot" : "New bot"}</DialogTitle>
            <DialogDescription>
              A name, a job, and a model — your bot keeps its memory and keeps working.
            </DialogDescription>
          </DialogHeader>

          <div className="grid gap-4 py-4">
            <div className="grid grid-cols-[1fr_5rem] gap-3">
              <div className="grid gap-1.5">
                <Label htmlFor="bot-name">Name</Label>
                <Input
                  id="bot-name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g. Scout"
                  autoFocus
                  required
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="bot-emoji">Emoji</Label>
                <Input
                  id="bot-emoji"
                  value={emoji}
                  onChange={(e) => setEmoji(e.target.value)}
                  maxLength={4}
                  className="text-center text-lg"
                  aria-describedby="bot-emoji-hint"
                />
                <p id="bot-emoji-hint" className="text-[10px] text-muted-foreground">
                  any emoji
                </p>
              </div>
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="bot-color">Color</Label>
              <select
                id="bot-color"
                value={color}
                onChange={(e) => setColor(e.target.value)}
                className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                {BOT_COLORS.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="bot-instructions">Job</Label>
              <textarea
                id="bot-instructions"
                value={instructions}
                onChange={(e) => setInstructions(e.target.value)}
                rows={3}
                placeholder="What does this bot do? e.g. Track prices of a watchlist and summarize changes daily."
                className="max-h-40 min-h-18 w-full resize-y rounded-md border border-input bg-transparent px-2.5 py-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 field-sizing-content"
              />
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="bot-model">Model</Label>
              <select
                id="bot-model"
                value={effectiveModel}
                onChange={(e) => setModel(e.target.value)}
                className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                {models?.models.length === 0 && <option value="">No models configured</option>}
                {[...byProvider.entries()].map(([provider, list]) => (
                  <optgroup key={provider} label={PROVIDER_LABEL[provider] ?? provider}>
                    {list.map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.label}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
            </div>

            <div className="grid gap-1.5">
              <div className="flex items-center justify-between">
                <Label htmlFor="bot-top-p">Top P</Label>
                <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <input
                    type="checkbox"
                    checked={topP === null}
                    onChange={(e) => setTopP(e.target.checked ? null : 0.9)}
                    className="size-3.5 accent-[var(--primary)]"
                  />
                  Provider default
                </label>
              </div>
              <input
                id="bot-top-p"
                type="range"
                min={0}
                max={1}
                step={0.05}
                value={topP ?? 0.9}
                disabled={topP === null}
                onChange={(e) => setTopP(Number(e.target.value))}
                className="h-1.5 w-full accent-[var(--primary)] disabled:opacity-40"
              />
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="bot-max-tokens">Max output tokens</Label>
              <input
                id="bot-max-tokens"
                type="number"
                min={0}
                max={200000}
                step={256}
                value={maxOutputTokens}
                onChange={(e) => setMaxOutputTokens(Math.max(0, Number(e.target.value) || 0))}
                placeholder="Provider default"
                className="h-9 rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
              />
            </div>

            {supportsReasoning && (
            <div className="grid gap-1.5">
              <Label htmlFor="bot-reasoning">Reasoning effort</Label>
              <select
                id="bot-reasoning"
                value={reasoning}
                onChange={(e) => setReasoning(e.target.value as typeof reasoning)}
                className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
              >
                <option value="">Provider default</option>
                <option value="low">Low</option>
                <option value="medium">Medium</option>
                <option value="high">High</option>
              </select>
            </div>
            )}

            <div className="flex items-center justify-between gap-3">
              <div className="grid gap-0.5">
                <Label htmlFor="bot-rag">Search documents</Label>
                <p className="text-muted-foreground text-xs">
                  Let the bot retrieve from your uploaded documents.
                </p>
              </div>
              <Switch id="bot-rag" checked={ragEnabled} onCheckedChange={setRagEnabled} />
            </div>

            <fieldset className="grid gap-3 rounded-lg border border-border/60 p-3">
              <legend className="px-1 text-xs font-medium text-muted-foreground">Unattended runs</legend>
              <div className="grid grid-cols-2 gap-3">
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-budget-daily">Daily budget (USD)</Label>
                  <Input
                    id="bot-budget-daily"
                    type="number"
                    min={0}
                    step={0.5}
                    value={budgetDaily}
                    onChange={(e) => setBudgetDaily(Math.max(0, Number(e.target.value) || 0))}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-budget-monthly">Monthly budget (USD)</Label>
                  <Input
                    id="bot-budget-monthly"
                    type="number"
                    min={0}
                    step={1}
                    value={budgetMonthly}
                    onChange={(e) => setBudgetMonthly(Math.max(0, Number(e.target.value) || 0))}
                  />
                </div>
              </div>
              <p className="-mt-1 text-[11px] text-muted-foreground">
                0 means unlimited. Caps count this bot&apos;s own runs (UTC day and month) and stop
                it before it overspends.
              </p>
              <div className="grid gap-1.5">
                <Label htmlFor="bot-retries">Retries on failure</Label>
                <select
                  id="bot-retries"
                  value={maxRetries}
                  onChange={(e) => setMaxRetries(Number(e.target.value))}
                  className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
                >
                  {[0, 1, 2, 3, 4, 5].map((n) => (
                    <option key={n} value={n}>
                      {n === 0 ? "Don't retry" : `${n} ${n === 1 ? "retry" : "retries"} with backoff`}
                    </option>
                  ))}
                </select>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="bot-notify-on">Notify me</Label>
                <select
                  id="bot-notify-on"
                  value={notifyOn}
                  onChange={(e) => setNotifyOn(e.target.value as BotNotifyOn)}
                  className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none"
                >
                  <option value="failure">When a run fails or hits a budget</option>
                  <option value="always">After every run</option>
                  <option value="none">Never</option>
                </select>
              </div>
              <div className="flex items-center justify-between gap-3">
                <Label htmlFor="bot-notify-email">Also email me</Label>
                <Switch id="bot-notify-email" checked={notifyEmail} onCheckedChange={setNotifyEmail} />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="bot-webhook">Webhook URL</Label>
                <Input
                  id="bot-webhook"
                  type="url"
                  value={webhookUrl}
                  onChange={(e) => setWebhookUrl(e.target.value)}
                  placeholder="https://hooks.slack.com/… (optional)"
                />
              </div>
            </fieldset>
          </div>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="brand" disabled={!name.trim() || saving}>
              {saving ? "Saving…" : bot ? "Save changes" : "Create bot"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
