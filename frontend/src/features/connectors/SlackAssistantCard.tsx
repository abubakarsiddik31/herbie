import { useState } from "react";
import { Check, Copy, Loader2, MessageSquare, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { useUnlinkSlackAssistant, type SlackChannelState } from "./useConnectors";

export function SlackAssistantCard({ slack, connected }: { slack: SlackChannelState; connected: boolean }) {
  const unlink = useUnlinkSlackAssistant();
  const [copied, setCopied] = useState(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(slack.requestUrl);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Could not copy the URL");
    }
  }

  return (
    <section className="space-y-3 rounded-xl border bg-card p-4 shadow-2xs" aria-label="Slack assistant">
      <div className="flex items-start gap-3">
        <div className="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <MessageSquare className="size-4" />
        </div>
        <div className="min-w-0 flex-1">
          <h2 className="text-sm font-semibold">Slack assistant</h2>
          <p className="text-xs text-muted-foreground">
            Message the Herbie app in Slack (a DM or an @mention) and it answers in the same thread. Only the Slack account that
            installed the app can talk to your assistant.
          </p>
        </div>
        {slack.linked && (
          <Button
            variant="ghost"
            size="sm"
            disabled={unlink.isPending}
            onClick={() => unlink.mutate(undefined, { onSuccess: () => toast.success("Slack assistant unlinked") })}
          >
            {unlink.isPending && <Loader2 className="size-3.5 animate-spin" />}
            Unlink
          </Button>
        )}
      </div>

      {!connected && !slack.linked ? (
        <p className="text-xs text-muted-foreground">Connect Slack above to enable the assistant.</p>
      ) : (
        <>
          <p className="text-xs">
            {slack.linked ? (
              <span className="text-emerald-700 dark:text-emerald-400">
                Linked to Slack member {slack.slackUserId} in workspace {slack.teamId}.
              </span>
            ) : (
              <span className="text-muted-foreground">
                Not linked yet. Reconnect Slack so the installing account can be recognised.
              </span>
            )}
          </p>
          {!slack.eventsConfigured && (
            <p role="alert" className="flex items-start gap-1.5 rounded-md bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-800 dark:text-amber-300">
              <TriangleAlert className="mt-0.5 size-3.5 shrink-0" />
              The server has no SLACK_SIGNING_SECRET, so inbound Slack messages are rejected.
            </p>
          )}
          <div className="space-y-1 text-xs">
            <span className="font-medium text-muted-foreground">Events request URL (Slack app → Event Subscriptions)</span>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 truncate rounded-md bg-muted px-2 py-1 font-mono">{slack.requestUrl}</code>
              <Button variant="outline" size="icon-xs" aria-label="Copy request URL" onClick={() => void copy()}>
                {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
              </Button>
            </div>
          </div>
        </>
      )}
    </section>
  );
}
