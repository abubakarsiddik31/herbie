import { useState } from "react";
import { Copy, History, RefreshCw, Settings2, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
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
import { TimezoneSelect } from "@/components/ui/timezone-select";
import { browserTimezone, formatDateTimeInTimezone } from "@/lib/timezones";
import { Switch } from "@/components/ui/switch";
import { useRegenerateWorkflowWebhook, useRollbackWorkflow, useWorkflowVersions } from "./useWorkflows";
import type { Workflow } from "@/lib/types";

interface WorkflowSettingsDialogProps {
  workflow: Workflow;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSave: (patch: Partial<Workflow>) => void;
}

export function WorkflowSettingsDialog({
  workflow,
  open,
  onOpenChange,
  onSave,
}: WorkflowSettingsDialogProps) {
  const [name, setName] = useState(workflow.name);
  const [description, setDescription] = useState(workflow.description);
  const [isActive, setIsActive] = useState(workflow.isActive);
  const [triggerType, setTriggerType] = useState(workflow.triggerType || "manual");
  const [exposeAsTool, setExposeAsTool] = useState(workflow.exposeAsTool);
  const [toolName, setToolName] = useState(workflow.toolName || "");
  const [toolDescription, setToolDescription] = useState(workflow.toolDescription || "");
  const [toolRequireApproval, setToolRequireApproval] = useState(workflow.toolRequireApproval ?? true);

  const [scheduleCron, setScheduleCron] = useState(workflow.scheduleCron || "");
  const [scheduleTimezone, setScheduleTimezone] = useState(
    workflow.scheduleTimezone || browserTimezone(),
  );
  const { data: versions } = useWorkflowVersions(workflow.id, open);
  const rollback = useRollbackWorkflow();
  const regenerateWebhook = useRegenerateWorkflowWebhook();

  function handleRollback(version: number) {
    if (!window.confirm(`Restore the graph from v${version}? This creates a new version; nothing is lost.`)) return;
    rollback.mutate(
      { id: workflow.id, version },
      {
        onSuccess: () => {
          toast.success(`Restored v${version}`);
          onOpenChange(false);
        },
        onError: (err) => toast.error(err instanceof Error ? err.message : "Rollback failed"),
      },
    );
  }

  const apiBase = window.location.origin;
  const webhookUrl = workflow.webhookSlug ? `${apiBase}/api/webhooks/${workflow.webhookSlug}` : "";

  function copyWebhookUrl() {
    if (!webhookUrl) return;
    navigator.clipboard.writeText(webhookUrl);
    toast.success("Webhook URL copied to clipboard");
  }

  function copyWebhookSecret() {
    if (!workflow.webhookSecret) return;
    navigator.clipboard.writeText(workflow.webhookSecret);
    toast.success("Webhook secret copied to clipboard");
  }

  function handleRegenerateSecret() {
    if (!window.confirm("Rotate the webhook secret? Callers using the old secret will stop working.")) return;
    regenerateWebhook.mutate(workflow.id, {
      onSuccess: () => toast.success("Webhook secret rotated"),
      onError: (err) => toast.error(err instanceof Error ? err.message : "Rotation failed"),
    });
  }

  function handleSave() {
    if (!name.trim()) {
      toast.error("Workflow name is required");
      return;
    }
    if (triggerType === "schedule" && !scheduleCron.trim()) {
      toast.error("Enter a cron schedule, e.g. 0 9 * * 1-5");
      return;
    }
    // Webhook slug and secret are generated server-side; the client never
    // sends them.
    onSave({
      name: name.trim(),
      description: description.trim(),
      isActive,
      triggerType,
      exposeAsTool,
      toolName: toolName.trim(),
      toolDescription: toolDescription.trim(),
      toolRequireApproval,
      ...(triggerType === "schedule"
        ? { scheduleCron: scheduleCron.trim(), scheduleTimezone: scheduleTimezone.trim() || "UTC" }
        : {}),
    });
    onOpenChange(false);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base">
            <Settings2 className="size-4 text-primary" />
            <span>Workflow Settings</span>
          </DialogTitle>
          <DialogDescription className="text-xs">
            Configure triggers, webhook URLs, and chatbot agent tool integration.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 py-2 text-xs">
          <div className="space-y-1.5">
            <Label htmlFor="wf-name" className="text-xs">Workflow Name</Label>
            <Input
              id="wf-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="e.g. Daily GitHub Digest"
              className="h-8 text-xs"
            />
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="wf-desc" className="text-xs">Description</Label>
            <Input
              id="wf-desc"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="What this workflow automates..."
              className="h-8 text-xs"
            />
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="wf-trigger" className="text-xs">Primary Trigger Type</Label>
            <select
              id="wf-trigger"
              value={triggerType}
              onChange={(e) => setTriggerType(e.target.value)}
              className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
            >
              <option value="manual">Manual Execution</option>
              <option value="webhook">Incoming Webhook</option>
              <option value="schedule">Schedule (cron)</option>
              <option value="chat_agent">Chat Agent Tool</option>
            </select>
          </div>

          <div className="flex items-center justify-between rounded-lg border border-border p-3">
            <div>
              <p className="font-semibold text-foreground">Active Status</p>
              <p className="text-[11px] text-muted-foreground">
                When active, incoming webhooks and agent tool calls are processed.
              </p>
            </div>
            <Switch checked={isActive} onCheckedChange={setIsActive} />
          </div>

          {triggerType === "schedule" && (
            <div className="space-y-3 rounded-lg border border-border p-3">
              <p className="font-semibold text-foreground">Schedule</p>
              <div className="space-y-1">
                <Label htmlFor="wf-cron" className="text-xs">Cron (minute hour day month weekday)</Label>
                <Input
                  id="wf-cron"
                  value={scheduleCron}
                  onChange={(e) => setScheduleCron(e.target.value)}
                  placeholder="0 9 * * 1-5"
                  className="h-8 font-mono text-xs"
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="wf-tz" className="text-xs">Timezone</Label>
                <TimezoneSelect
                  id="wf-tz"
                  value={scheduleTimezone}
                  onChange={setScheduleTimezone}
                  className="h-8 text-xs"
                />
              </div>
              <p className="text-[10px] text-muted-foreground">
                Fires only while the workflow is Active. Minimum interval is 1 minute.
                {workflow.nextRunAt ? ` Next run: ${formatDateTimeInTimezone(workflow.nextRunAt, scheduleTimezone || workflow.scheduleTimezone || "UTC")}.` : ""}
              </p>
            </div>
          )}

          {/* Webhook Configuration */}
          {triggerType === "webhook" && (
            <div className="space-y-3 rounded-lg border border-border p-3">
              <p className="font-semibold text-foreground">Webhook Integration</p>
              <p className="text-[11px] text-muted-foreground">
                The URL and secret are generated for you. Callers must send the secret in the
                X-Webhook-Secret (or Authorization: Bearer) header.
              </p>

              {webhookUrl && (
                <div className="space-y-1">
                  <Label className="text-xs">Public Webhook URL</Label>
                  <div className="flex gap-1.5">
                    <Input readOnly value={webhookUrl} className="h-8 font-mono text-[11px] bg-muted/40" />
                    <Button variant="outline" size="icon-xs" onClick={copyWebhookUrl} className="size-8 shrink-0">
                      <Copy className="size-3.5" />
                    </Button>
                  </div>
                </div>
              )}

              {workflow.webhookSecret && (
                <div className="space-y-1">
                  <Label className="text-xs">Webhook Secret</Label>
                  <div className="flex gap-1.5">
                    <Input readOnly type="password" value={workflow.webhookSecret} className="h-8 font-mono text-[11px] bg-muted/40" />
                    <Button variant="outline" size="icon-xs" onClick={copyWebhookSecret} className="size-8 shrink-0">
                      <Copy className="size-3.5" />
                    </Button>
                    <Button
                      variant="outline"
                      size="icon-xs"
                      onClick={handleRegenerateSecret}
                      disabled={regenerateWebhook.isPending}
                      className="size-8 shrink-0"
                      title="Rotate secret"
                    >
                      <RefreshCw className="size-3.5" />
                    </Button>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Chatbot Agent Tool Bridge */}
          <div className="space-y-3 rounded-lg border border-border p-3">
            <div className="flex items-center justify-between">
              <div>
                <p className="font-semibold text-foreground">Expose as Agent Tool</p>
                <p className="text-[11px] text-muted-foreground">
                  The chatbot agent can automatically invoke this workflow during chat!
                </p>
              </div>
              <Switch checked={exposeAsTool} onCheckedChange={setExposeAsTool} />
            </div>

            {exposeAsTool && (
              <>
                <div className="space-y-1">
                  <Label htmlFor="tool-name" className="text-xs">Tool Name</Label>
                  <Input
                    id="tool-name"
                    value={toolName}
                    onChange={(e) => setToolName(e.target.value)}
                    placeholder="e.g. run_daily_sync"
                    className="h-8 font-mono text-xs"
                  />
                </div>

                <div className="space-y-1">
                  <Label htmlFor="tool-desc" className="text-xs">Model Description</Label>
                  <Input
                    id="tool-desc"
                    value={toolDescription}
                    onChange={(e) => setToolDescription(e.target.value)}
                    placeholder="Explain when the model should call this workflow..."
                    className="h-8 text-xs"
                  />
                </div>

                <div className="flex items-center justify-between rounded-md border border-amber-500/30 bg-amber-500/5 p-2.5">
                  <div className="space-y-0.5 pr-2">
                    <p className="font-medium text-xs text-foreground flex items-center gap-1.5">
                      <ShieldCheck className="size-3.5 text-amber-600 dark:text-amber-400" />
                      <span>Require Approval Before Execution</span>
                    </p>
                    <p className="text-[10px] text-muted-foreground">
                      Pause the AI run and require human confirmation before invoking external tools.
                    </p>
                  </div>
                  <Switch checked={toolRequireApproval} onCheckedChange={setToolRequireApproval} />
                </div>
              </>
            )}
          </div>

          {versions && versions.length > 0 && (
            <div className="space-y-2 rounded-lg border border-border p-3" data-testid="version-history">
              <p className="flex items-center gap-1.5 font-semibold text-foreground">
                <History className="size-3.5" />
                Version history
              </p>
              <ul className="max-h-36 space-y-1 overflow-y-auto">
                {versions.map((v) => (
                  <li key={v.version} className="flex items-center justify-between gap-2 text-[11px]">
                    <span className="min-w-0 truncate">
                      <span className="font-mono font-semibold">v{v.version}</span>
                      <span className="text-muted-foreground">
                        {" "}· {new Date(v.createdAt).toLocaleString()}
                        {v.note ? ` · ${v.note}` : ""}
                      </span>
                    </span>
                    {v.version === workflow.version ? (
                      <span className="shrink-0 text-[10px] text-muted-foreground">current</span>
                    ) : (
                      <Button
                        variant="outline"
                        size="sm"
                        className="h-6 shrink-0 px-2 text-[10px]"
                        disabled={rollback.isPending}
                        onClick={() => handleRollback(v.version)}
                      >
                        Restore
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button variant="brand" size="sm" onClick={handleSave}>
            Save Changes
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
