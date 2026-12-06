import { useEffect, useState } from "react";
import { toast } from "sonner";
import { ApiError, apiUrl } from "@/lib/api";
import type { BotRoutine, RoutineTriggerType } from "@/lib/types";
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
import {
  useCreateRoutine,
  useRegenerateRoutineWebhook,
  useUpdateRoutine,
} from "@/features/bots/useBots";
import { TimezoneSelect } from "@/components/ui/timezone-select";
import {
  browserTimezone,
  isValidTimezone,
  timezoneLabel,
} from "@/lib/timezones";

export { ROUTINE_TIMEZONES } from "@/lib/timezones";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  botId: string;
  routine?: BotRoutine;
}

// RoutineFormDialog creates a new routine (no `routine`) or edits an existing
// one. A 400 invalid_schedule from the server (bad cron expression) is shown
// inline under the schedule field in addition to the toast.
export function RoutineFormDialog({ open, onOpenChange, botId, routine }: Props) {
  const createRoutine = useCreateRoutine(botId);
  const updateRoutine = useUpdateRoutine(botId);
  const regenerate = useRegenerateRoutineWebhook(botId);
  const saving = routine ? updateRoutine.isPending : createRoutine.isPending;

  const [name, setName] = useState("");
  const [schedule, setSchedule] = useState("");
  const [browserTz] = useState(browserTimezone);
  const [timezone, setTimezone] = useState<string>(browserTz);
  const [prompt, setPrompt] = useState("");
  const [scheduleError, setScheduleError] = useState<string | null>(null);
  const [timezoneError, setTimezoneError] = useState<string | null>(null);
  const [triggerType, setTriggerType] = useState<RoutineTriggerType>("cron");
  // Held locally so a regenerated secret shows immediately — the `routine`
  // prop is a snapshot taken when the dialog opened.
  const [webhookPath, setWebhookPath] = useState("");
  const [confirmRegen, setConfirmRegen] = useState(false);
  const [copied, setCopied] = useState(false);

  // Re-seed the form each time the dialog opens so cancels never leak edits
  // and a previous schedule error never carries over.
  useEffect(() => {
    if (open) {
      setName(routine?.name ?? "");
      setSchedule(routine?.schedule ?? "");
      setTimezone(routine?.timezone ?? browserTz);
      setPrompt(routine?.prompt ?? "");
      setScheduleError(null);
      setTimezoneError(null);
      setTriggerType(routine?.triggerType ?? "cron");
      setWebhookPath(routine?.webhookPath ?? "");
      setConfirmRegen(false);
      setCopied(false);
    }
  }, [open, routine, browserTz]);

  const isWebhook = triggerType === "webhook";
  // A webhook URL exists only once the routine is saved as a webhook routine.
  const savedAsWebhook = routine?.triggerType === "webhook" && webhookPath !== "";
  const webhookUrl = webhookPath ? apiUrl(webhookPath) : "";
  const canSubmit = !!name.trim() && !!prompt.trim() && (isWebhook || !!schedule.trim());

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(webhookUrl);
      setCopied(true);
      toast.success("Webhook URL copied");
    } catch {
      toast.error("Could not copy — select the URL and copy it manually");
    }
  }

  async function handleRegenerate() {
    if (!routine) return;
    try {
      const res = await regenerate.mutateAsync(routine.id);
      setWebhookPath(res.routine.webhookPath);
      setConfirmRegen(false);
      setCopied(false);
      toast.success("Webhook secret regenerated — the old URL no longer works");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to regenerate secret");
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!canSubmit) return;
    setScheduleError(null);
    setTimezoneError(null);
    if (!isWebhook && !isValidTimezone(timezone.trim())) {
      setTimezoneError(`Unknown timezone "${timezone.trim()}". Pick one from the list.`);
      return;
    }
    const body = {
      name: name.trim(),
      schedule: isWebhook ? "" : schedule.trim(),
      timezone,
      prompt: prompt.trim(),
      triggerType,
    };
    try {
      if (routine) {
        await updateRoutine.mutateAsync({ routineId: routine.id, ...body });
        toast.success("Routine updated");
      } else {
        await createRoutine.mutateAsync(body);
        toast.success("Routine created");
      }
      onOpenChange(false);
    } catch (err) {
      if (err instanceof ApiError && err.code === "invalid_schedule") {
        if (/timezone/i.test(err.message)) {
          setTimezoneError(err.message);
        } else {
          setScheduleError(err.message);
        }
        toast.error(err.message);
      } else {
        toast.error(err instanceof ApiError ? err.message : "Failed to save routine");
      }
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="sm:max-w-md">
        <form onSubmit={handleSubmit}>
          <DialogHeader>
            <DialogTitle>{routine ? "Edit routine" : "New routine"}</DialogTitle>
            <DialogDescription>
              {isWebhook
                ? "The bot runs this prompt whenever the webhook URL is called, with the request payload as input."
                : "The bot runs this prompt on a schedule, with its full memory and tools."}
            </DialogDescription>
          </DialogHeader>

          <div className="grid gap-4 py-4">
            <div className="grid gap-1.5">
              <Label htmlFor="routine-name">Name</Label>
              <Input
                id="routine-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="e.g. Morning digest"
                autoFocus
                required
              />
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="routine-trigger">Trigger</Label>
              <select
                id="routine-trigger"
                value={triggerType}
                onChange={(e) => setTriggerType(e.target.value as RoutineTriggerType)}
                className="h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                <option value="cron">Schedule (cron)</option>
                <option value="webhook">Inbound webhook</option>
              </select>
            </div>

            {isWebhook ? (
              <div className="grid gap-1.5" data-testid="webhook-section">
                <Label htmlFor="routine-webhook-url">Webhook URL</Label>
                {savedAsWebhook ? (
                  <>
                    <div className="flex gap-1.5">
                      <Input
                        id="routine-webhook-url"
                        readOnly
                        value={webhookUrl}
                        onFocus={(e) => e.currentTarget.select()}
                        className="font-mono text-xs"
                      />
                      <Button type="button" variant="outline" onClick={handleCopy}>
                        {copied ? "Copied" : "Copy"}
                      </Button>
                    </div>
                    <p className="text-[10px] text-muted-foreground">
                      POST JSON (up to 64 KiB) to this URL. Treat it like a password: anyone with it can
                      start this routine.
                    </p>
                    <p className="text-[10px] text-muted-foreground">
                      Last fired:{" "}
                      {routine?.lastRunAt ? new Date(routine.lastRunAt).toLocaleString() : "never"}
                    </p>
                    {confirmRegen ? (
                      <div className="flex items-center gap-1.5" role="group" aria-label="Confirm regenerate">
                        <span className="text-xs text-destructive">The current URL will stop working.</span>
                        <Button
                          type="button"
                          size="sm"
                          variant="destructive"
                          onClick={handleRegenerate}
                          disabled={regenerate.isPending}
                        >
                          {regenerate.isPending ? "Regenerating…" : "Yes, regenerate"}
                        </Button>
                        <Button type="button" size="sm" variant="ghost" onClick={() => setConfirmRegen(false)}>
                          Keep
                        </Button>
                      </div>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="w-fit"
                        onClick={() => setConfirmRegen(true)}
                      >
                        Regenerate secret
                      </Button>
                    )}
                  </>
                ) : (
                  <p className="text-xs text-muted-foreground">
                    {routine
                      ? "Save to switch this routine to a webhook — its URL appears here."
                      : "The secret URL is generated when you create the routine."}
                  </p>
                )}
              </div>
            ) : (
              <>
                <div className="grid gap-1.5">
                  <Label htmlFor="routine-schedule">Schedule</Label>
                  <Input
                    id="routine-schedule"
                    value={schedule}
                    onChange={(e) => setSchedule(e.target.value)}
                    placeholder="0 8 * * 1-5"
                    className="font-mono"
                    aria-describedby="routine-schedule-hint"
                    required
                  />
                  <p id="routine-schedule-hint" className="text-[10px] text-muted-foreground">
                    m h dom mon dow — e.g. "0 8 * * 1-5" = weekdays at 08:00 in the timezone
                    below
                  </p>
                  {scheduleError && (
                    <p role="alert" className="text-xs text-destructive">
                      {scheduleError}
                    </p>
                  )}
                </div>

                <div className="grid gap-1.5">
                  <Label htmlFor="routine-timezone">Timezone</Label>
                  <TimezoneSelect
                    id="routine-timezone"
                    value={timezone}
                    onChange={(value) => {
                      setTimezone(value);
                      setTimezoneError(null);
                    }}
                  />
                  <p className="text-[10px] text-muted-foreground">
                    Schedule times are interpreted in {timezoneLabel(timezone)}.
                    {timezone !== browserTz &&
                      ` Your browser is in ${timezoneLabel(browserTz)}.`}
                  </p>
                  {timezoneError && (
                    <p role="alert" className="text-xs text-destructive">
                      {timezoneError}
                    </p>
                  )}
                </div>
              </>
            )}

            <div className="grid gap-1.5">
              <Label htmlFor="routine-prompt">Prompt</Label>
              <textarea
                id="routine-prompt"
                value={prompt}
                onChange={(e) => setPrompt(e.target.value)}
                rows={3}
                placeholder="What should the bot do on each run? e.g. Summarize yesterday's emails and post the digest."
                className="max-h-40 min-h-18 w-full resize-y rounded-md border border-input bg-transparent px-2.5 py-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 field-sizing-content"
                required
              />
            </div>
          </div>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="brand" disabled={!canSubmit || saving}>
              {saving ? "Saving…" : routine ? "Save changes" : "Create routine"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
