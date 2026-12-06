import { useState } from "react";
import { Link } from "react-router";
import { Loader2, Newspaper, Play, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { TimezoneSelect } from "@/components/ui/timezone-select";
import { browserTimezone, formatDateTimeInTimezone } from "@/lib/timezones";
import {
  DIGEST_SOURCES,
  useDeleteDigest,
  useRunDigest,
  useSaveDigest,
  type Digest,
  type DigestSource,
} from "./useConnectors";

const PRESETS = [
  { label: "Every day at 8:00", value: "0 8 * * *" },
  { label: "Weekdays at 8:00", value: "0 8 * * 1-5" },
  { label: "Mondays at 8:00", value: "0 8 * * 1" },
];
const CUSTOM = "custom";
const WINDOWS = [
  { label: "Last 24 hours", value: 24 },
  { label: "Last 2 days", value: 48 },
  { label: "Last 7 days", value: 168 },
];
const SOURCE_LABEL: Record<DigestSource, string> = { drive: "Google Drive", gmail: "Gmail", notion: "Notion" };
const FIELD = "h-8 rounded-md border bg-background px-2 text-xs outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

function fmt(iso?: string): string {
  return iso ? new Date(iso).toLocaleString() : "—";
}

export function DigestCard({ digest, slackConnected }: { digest: Digest; slackConnected: boolean }) {
  const save = useSaveDigest();
  const remove = useDeleteDigest();
  const run = useRunDigest();

  const initialSchedule = digest.schedule ?? PRESETS[0].value;
  const [preset, setPreset] = useState(PRESETS.some((p) => p.value === initialSchedule) ? initialSchedule : CUSTOM);
  const [custom, setCustom] = useState(initialSchedule);
  const [timezone, setTimezone] = useState(digest.timezone ?? browserTimezone());
  const [sources, setSources] = useState<string[]>(digest.configured ? digest.sources : [...DIGEST_SOURCES]);
  const [windowHours, setWindowHours] = useState(digest.windowHours ?? 24);
  const [slackChannel, setSlackChannel] = useState(digest.slackChannel ?? "");
  const [enabled, setEnabled] = useState(digest.configured ? digest.enabled : true);

  function message(err: unknown): string {
    return err instanceof ApiError || err instanceof Error ? err.message : "Something went wrong";
  }

  async function onSave() {
    try {
      await save.mutateAsync({
        schedule: (preset === CUSTOM ? custom : preset).trim(),
        timezone: timezone.trim(),
        sources,
        windowHours,
        slackChannel: slackConnected ? slackChannel.trim() : "",
        enabled,
      });
      toast.success("Digest saved");
    } catch (err) {
      toast.error(message(err));
    }
  }

  async function onRun() {
    try {
      await run.mutateAsync();
      toast.success("Digest queued — it will appear in the digest conversation shortly");
    } catch (err) {
      toast.error(message(err));
    }
  }

  async function onRemove() {
    try {
      await remove.mutateAsync();
      toast.success("Digest removed");
    } catch (err) {
      toast.error(message(err));
    }
  }

  return (
    <section className="space-y-4 rounded-xl border bg-card p-4 shadow-2xs" aria-label="Scheduled digest">
      <div className="flex items-start gap-3">
        <div className="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <Newspaper className="size-4" />
        </div>
        <div className="min-w-0 flex-1">
          <h2 className="text-sm font-semibold">Scheduled digest</h2>
          <p className="text-xs text-muted-foreground">
            A recurring briefing of what changed in Drive, Gmail and Notion. It runs as a bot on your usage budget; sources that
            are not connected are skipped.
          </p>
        </div>
        <div className="flex items-center gap-2 text-xs">
          <Label htmlFor="digest-enabled">Enabled</Label>
          <Switch id="digest-enabled" checked={enabled} onCheckedChange={setEnabled} />
        </div>
      </div>

      <fieldset className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
        <legend className="mb-1 text-[11px] font-medium text-muted-foreground">Sources</legend>
        {DIGEST_SOURCES.map((s) => (
          <label key={s} className="flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={sources.includes(s)}
              onChange={() => setSources((cur) => (cur.includes(s) ? cur.filter((x) => x !== s) : [...cur, s]))}
            />
            {SOURCE_LABEL[s]}
          </label>
        ))}
      </fieldset>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="space-y-1 text-xs">
          <span className="font-medium text-muted-foreground">Schedule</span>
          <select aria-label="Schedule" className={`${FIELD} w-full`} value={preset} onChange={(e) => setPreset(e.target.value)}>
            {PRESETS.map((p) => (
              <option key={p.value} value={p.value}>
                {p.label}
              </option>
            ))}
            <option value={CUSTOM}>Custom cron…</option>
          </select>
        </label>
        {preset === CUSTOM && (
          <label className="space-y-1 text-xs">
            <span className="font-medium text-muted-foreground">Cron (m h dom mon dow)</span>
            <Input aria-label="Cron expression" className="h-8 font-mono text-xs" value={custom} onChange={(e) => setCustom(e.target.value)} />
          </label>
        )}
        <label className="space-y-1 text-xs">
          <span className="font-medium text-muted-foreground">Timezone</span>
          <TimezoneSelect aria-label="Timezone" value={timezone} onChange={setTimezone} className="h-8 text-xs" />
        </label>
        <label className="space-y-1 text-xs">
          <span className="font-medium text-muted-foreground">Look back</span>
          <select aria-label="Look back" className={`${FIELD} w-full`} value={windowHours} onChange={(e) => setWindowHours(Number(e.target.value))}>
            {WINDOWS.map((w) => (
              <option key={w.value} value={w.value}>
                {w.label}
              </option>
            ))}
          </select>
        </label>
        {slackConnected && (
          <label className="space-y-1 text-xs sm:col-span-2">
            <span className="font-medium text-muted-foreground">Also post to Slack channel ID (optional)</span>
            <Input
              aria-label="Slack channel ID"
              className="h-8 font-mono text-xs"
              placeholder="C0123456789"
              value={slackChannel}
              onChange={(e) => setSlackChannel(e.target.value)}
            />
          </label>
        )}
      </div>

      {digest.configured && (
        <p className="text-xs text-muted-foreground">
          Next run{" "}
          {digest.nextRunAt ? formatDateTimeInTimezone(digest.nextRunAt, timezone) : "—"} ·
          last run {fmt(digest.lastRunAt)}
          {digest.conversationId && (
            <>
              {" · "}
              <Link className="underline" to={`/chat/${digest.conversationId}`}>
                Open digest conversation
              </Link>
            </>
          )}
        </p>
      )}

      <div className="flex flex-wrap justify-end gap-2">
        {digest.configured && (
          <>
            <Button variant="ghost" size="sm" onClick={() => void onRemove()} disabled={remove.isPending}>
              <Trash2 className="size-3.5" /> Remove
            </Button>
            <Button variant="outline" size="sm" onClick={() => void onRun()} disabled={run.isPending}>
              {run.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />} Run now
            </Button>
          </>
        )}
        <Button size="sm" onClick={() => void onSave()} disabled={save.isPending}>
          {save.isPending && <Loader2 className="size-3.5 animate-spin" />}
          {digest.configured ? "Save changes" : "Schedule digest"}
        </Button>
      </div>
    </section>
  );
}
