import { useState } from "react";
import {
  AlertCircle,
  CheckCircle2,
  Copy,
  Loader2,
  PanelRightClose,
  PanelRightOpen,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { useTools } from "@/features/tools/useTools";
import { getNodeDefinition } from "./nodeTypes";
import { PayloadViewer } from "./PayloadViewer";
import type { NodeExecutionResult } from "@/lib/types";

interface NodeInspectorProps {
  node: {
    id: string;
    type: string;
    name: string;
    data: Record<string, unknown>;
  };
  executionResult?: NodeExecutionResult;
  webhookSlug?: string | null;
  onUpdate: (data: { name: string; config: Record<string, unknown> }) => void;
  onDelete: () => void;
  onClose: () => void;
}

export function NodeInspector({
  node,
  executionResult,
  webhookSlug,
  onUpdate,
  onDelete,
  onClose,
}: NodeInspectorProps) {
  const def = getNodeDefinition(node.type);
  const [activeTab, setActiveTab] = useState<"config" | "result">(executionResult ? "result" : "config");
  const [isExpanded, setIsExpanded] = useState(false);

  const [name, setName] = useState(node.name || def.label);
  const [config, setConfig] = useState<Record<string, unknown>>({
    ...def.defaultData,
    ...node.data,
  });

  const { data: userTools } = useTools();

  const retryCfg = (config.retry as { maxAttempts?: number; delayMs?: number; backoffFactor?: number } | undefined) ?? {};
  function updateRetry(key: "maxAttempts" | "delayMs" | "backoffFactor", value: number) {
    updateConfig("retry", { ...retryCfg, [key]: value });
  }

  function updateConfig(key: string, value: unknown) {
    const next = { ...config, [key]: value };
    setConfig(next);
    onUpdate({ name, config: next });
  }

  function handleNameChange(newName: string) {
    setName(newName);
    onUpdate({ name: newName, config });
  }

  const apiBase = window.location.origin;
  const webhookUrl = webhookSlug ? `${apiBase}/api/webhooks/${webhookSlug}` : "";

  function copyWebhookUrl() {
    if (!webhookUrl) return;
    navigator.clipboard.writeText(webhookUrl);
    toast.success("Webhook URL copied to clipboard");
  }

  return (
    <aside
      className={cn(
        "flex h-full flex-col border-l border-border bg-card shadow-xl z-20 transition-all duration-200",
        isExpanded ? "w-[560px] max-w-[90vw]" : "w-84 md:w-96"
      )}
    >
      {/* Header */}
      <div className="flex items-center justify-between border-b border-border/60 p-3.5 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          <div className="flex size-7 shrink-0 items-center justify-center rounded-md border border-border bg-muted">
            <def.icon className="size-4 text-primary" />
          </div>
          <div className="min-w-0">
            <h3 className="text-xs font-semibold text-foreground tracking-tight truncate">{def.label}</h3>
            <p className="text-[10px] text-muted-foreground font-mono truncate">ID: {node.id}</p>
          </div>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={() => setIsExpanded(!isExpanded)}
            className="text-muted-foreground hover:text-foreground"
            title={isExpanded ? "Standard width" : "Expand drawer width"}
          >
            {isExpanded ? <PanelRightClose className="size-4" /> : <PanelRightOpen className="size-4" />}
          </Button>
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={onDelete}
            className="text-muted-foreground hover:text-destructive"
            title="Delete node"
          >
            <Trash2 className="size-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={onClose}
            className="text-muted-foreground hover:text-foreground"
          >
            <X className="size-4" />
          </Button>
        </div>
      </div>

      {/* Tabs */}
      <div className="flex border-b border-border/60 px-3 pt-2 gap-2 text-xs shrink-0">
        <button
          type="button"
          onClick={() => setActiveTab("config")}
          className={`pb-2 font-medium transition-colors border-b-2 ${
            activeTab === "config"
              ? "border-primary text-foreground"
              : "border-transparent text-muted-foreground hover:text-foreground"
          }`}
        >
          Parameters
        </button>
        <button
          type="button"
          onClick={() => setActiveTab("result")}
          className={`pb-2 font-medium transition-colors border-b-2 flex items-center gap-1.5 ${
            activeTab === "result"
              ? "border-primary text-foreground"
              : "border-transparent text-muted-foreground hover:text-foreground"
          }`}
        >
          <span>Output Data</span>
          {executionResult && (
            <span
              className={`size-1.5 rounded-full ${
                executionResult.status === "success" ? "bg-emerald-500" : "bg-destructive"
              }`}
            />
          )}
        </button>
      </div>

      {/* Content */}
      <div className="flex-1 min-h-0 min-w-0 overflow-y-auto p-4">
        {activeTab === "config" ? (
          <div className="space-y-4 text-xs min-w-0">
            {/* Step Name */}
            <div className="space-y-1.5">
              <Label htmlFor="node-name" className="text-xs">Step Title</Label>
              <Input
                id="node-name"
                value={name}
                onChange={(e) => handleNameChange(e.target.value)}
                placeholder="e.g. Fetch Current Temperature"
                className="h-8 text-xs"
              />
            </div>

            {/* Node-specific configuration fields */}
            {node.type === "webhook" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Incoming Webhook URL</Label>
                  <div className="flex gap-1.5">
                    <Input
                      readOnly
                      value={webhookUrl || "Activate webhook in workflow settings"}
                      className="h-8 font-mono text-[11px] bg-muted/50"
                    />
                    <Button
                      variant="outline"
                      size="icon-xs"
                      onClick={copyWebhookUrl}
                      disabled={!webhookUrl}
                      className="size-8 shrink-0"
                    >
                      <Copy className="size-3.5" />
                    </Button>
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    Accepts POST or GET requests. Headers, query params, and JSON body will flow into downstream steps as <code className="font-mono bg-muted px-1 rounded">{"{{ $json }}"}</code>.
                  </p>
                </div>
              </div>
            )}

            {node.type === "http_request" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">HTTP Method</Label>
                  <select
                    value={(config.method as string) || "GET"}
                    onChange={(e) => updateConfig("method", e.target.value)}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="GET">GET</option>
                    <option value="POST">POST</option>
                    <option value="PUT">PUT</option>
                    <option value="PATCH">PATCH</option>
                    <option value="DELETE">DELETE</option>
                  </select>
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">Request URL</Label>
                  <Input
                    value={(config.url as string) || ""}
                    onChange={(e) => updateConfig("url", e.target.value)}
                    placeholder="https://api.example.com/items/{{ $json.id }}"
                    className="h-8 font-mono text-xs"
                  />
                  <p className="text-[10px] text-muted-foreground">
                    Expressions like <code className="font-mono bg-muted px-1 rounded">{"{{ $json.key }}"}</code> or <code className="font-mono bg-muted px-1 rounded">{"{{ $credentials.name.token }}"}</code> are evaluated dynamically.
                  </p>
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">Authentication</Label>
                  <select
                    value={((config.auth as { type?: string })?.type) || "none"}
                    onChange={(e) => {
                      const prev = (config.auth as Record<string, unknown>) || {};
                      updateConfig("auth", { ...prev, type: e.target.value });
                    }}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="none">No Auth</option>
                    <option value="bearer">Bearer Token</option>
                    <option value="basic">Basic Auth</option>
                    <option value="api_key">API Key</option>
                  </select>
                </div>

                {((config.auth as { type?: string })?.type === "bearer") && (
                  <div className="space-y-1.5">
                    <Label className="text-xs">Bearer Token</Label>
                    <Input
                      value={((config.auth as { token?: string })?.token) || ""}
                      onChange={(e) => {
                        const prev = (config.auth as Record<string, unknown>) || {};
                        updateConfig("auth", { ...prev, token: e.target.value });
                      }}
                      placeholder="token or {{ $credentials.my_token.token }}"
                      className="h-8 font-mono text-xs"
                    />
                  </div>
                )}

                {((config.method as string) !== "GET" && (config.method as string) !== "DELETE") && (
                  <div className="space-y-1.5">
                    <Label className="text-xs">JSON Request Body</Label>
                    <textarea
                      value={
                        typeof config.body === "object"
                          ? JSON.stringify(config.body, null, 2)
                          : (config.body as string) || ""
                      }
                      onChange={(e) => updateConfig("body", e.target.value)}
                      placeholder={'{\n  "query": "{{ $json.text }}"\n}'}
                      rows={5}
                      className="w-full rounded-md border border-input bg-background p-2 font-mono text-xs outline-none focus-visible:border-ring"
                    />
                  </div>
                )}
              </div>
            )}

            {(node.type === "golem_tool" || node.type === "herbie_tool") && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Select Herbie Tool</Label>
                  <select
                    value={(config.toolName as string) || ""}
                    onChange={(e) => updateConfig("toolName", e.target.value)}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="">-- Choose custom tool --</option>
                    {userTools?.map((t) => (
                      <option key={t.id} value={t.name}>
                        {t.name} ({t.description.slice(0, 40)}...)
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            )}

            {node.type === "llm_prompt" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">AI Model</Label>
                  <select
                    value={(config.model as string) || "gemini-2.5-flash"}
                    onChange={(e) => updateConfig("model", e.target.value)}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="gemini-2.5-flash">Gemini 2.5 Flash</option>
                    <option value="gemini-2.5-pro">Gemini 2.5 Pro</option>
                    <option value="gpt-4o">GPT-4o</option>
                    <option value="claude-3-5-sonnet">Claude 3.5 Sonnet</option>
                  </select>
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">System Prompt (optional)</Label>
                  <Input
                    value={(config.systemPrompt as string) || ""}
                    onChange={(e) => updateConfig("systemPrompt", e.target.value)}
                    placeholder="You are an expert concise assistant."
                    className="h-8 text-xs"
                  />
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">User Prompt Template</Label>
                  <textarea
                    value={(config.prompt as string) || ""}
                    onChange={(e) => updateConfig("prompt", e.target.value)}
                    placeholder="Extract the sentiment from:\n{{ $json.text }}"
                    rows={4}
                    className="w-full rounded-md border border-input bg-background p-2 font-mono text-xs outline-none focus-visible:border-ring"
                  />
                </div>

                <div className="flex items-center justify-between pt-1">
                  <Label htmlFor="json-out" className="text-xs">Extract JSON structure</Label>
                  <Switch
                    id="json-out"
                    checked={Boolean(config.jsonOutput)}
                    onCheckedChange={(checked) => updateConfig("jsonOutput", checked)}
                  />
                </div>
              </div>
            )}

            {node.type === "loop" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Items (array expression)</Label>
                  <Input
                    value={typeof config.items === "string" ? config.items : ""}
                    onChange={(e) => updateConfig("items", e.target.value)}
                    placeholder="{{ $json.items }}"
                    className="h-8 font-mono text-xs"
                  />
                  <p className="text-[10px] text-muted-foreground">
                    The Body branch runs once per item with <code>{"{{ $json.item }}"}</code> and <code>{"{{ $json.index }}"}</code>. Leave empty and set a count to repeat N times.
                  </p>
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <div className="space-y-1.5">
                    <Label className="text-xs">Repeat count</Label>
                    <Input
                      type="number"
                      min={0}
                      value={config.count === undefined ? "" : String(config.count)}
                      onChange={(e) => updateConfig("count", e.target.value === "" ? undefined : Number(e.target.value))}
                      className="h-8 text-xs"
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label className="text-xs">Max iterations</Label>
                    <Input
                      type="number"
                      min={1}
                      max={1000}
                      value={String(config.maxIterations ?? 100)}
                      onChange={(e) => updateConfig("maxIterations", Number(e.target.value) || 100)}
                      className="h-8 text-xs"
                    />
                  </div>
                </div>
              </div>
            )}

            {node.type === "condition" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Expression Variable</Label>
                  <Input
                    value={(config.variable as string) || ""}
                    onChange={(e) => updateConfig("variable", e.target.value)}
                    placeholder="{{ $json.status }}"
                    className="h-8 font-mono text-xs"
                  />
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">Comparison Operator</Label>
                  <select
                    value={(config.operator as string) || "equals"}
                    onChange={(e) => updateConfig("operator", e.target.value)}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="equals">Equals (==)</option>
                    <option value="not_equals">Not Equals (!=)</option>
                    <option value="contains">Contains substring</option>
                    <option value="not_contains">Does not contain</option>
                    <option value="greater_than">Greater than (&gt;)</option>
                    <option value="less_than">Less than (&lt;)</option>
                    <option value="is_empty">Is Empty / Nil</option>
                    <option value="is_not_empty">Is Not Empty</option>
                  </select>
                </div>

                <div className="space-y-1.5">
                  <Label className="text-xs">Comparison Value</Label>
                  <Input
                    value={(config.value as string) || ""}
                    onChange={(e) => updateConfig("value", e.target.value)}
                    placeholder="success or 100"
                    className="h-8 font-mono text-xs"
                  />
                </div>
              </div>
            )}

            {node.type === "code_transform" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Fields Definition (JSON mapping)</Label>
                  <textarea
                    value={
                      typeof config.fields === "object"
                        ? JSON.stringify(config.fields, null, 2)
                        : (config.fields as string) || ""
                    }
                    onChange={(e) => {
                      try {
                        const parsed = JSON.parse(e.target.value);
                        updateConfig("fields", parsed);
                      } catch {
                        // Keep text while typing
                      }
                    }}
                    placeholder={'{\n  "title": "{{ $json.body.issue.title }}",\n  "author": "{{ $json.body.sender.login }}"\n}'}
                    rows={6}
                    className="w-full rounded-md border border-input bg-background p-2 font-mono text-xs outline-none focus-visible:border-ring"
                  />
                  <p className="text-[10px] text-muted-foreground">
                    Constructs an output object with evaluated expressions for each field.
                  </p>
                </div>
              </div>
            )}

            {node.type === "slack" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Slack Webhook URL</Label>
                  <Input
                    value={(config.webhookUrl as string) || ""}
                    onChange={(e) => updateConfig("webhookUrl", e.target.value)}
                    placeholder="https://hooks.slack.com/services/..."
                    className="h-8 font-mono text-xs"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label className="text-xs">Message Text</Label>
                  <textarea
                    value={(config.text as string) || ""}
                    onChange={(e) => updateConfig("text", e.target.value)}
                    placeholder="New alert: {{ $json.message }}"
                    rows={3}
                    className="w-full rounded-md border border-input bg-background p-2 text-xs outline-none focus-visible:border-ring"
                  />
                </div>
              </div>
            )}

            {node.type === "discord" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Discord Webhook URL</Label>
                  <Input
                    value={(config.webhookUrl as string) || ""}
                    onChange={(e) => updateConfig("webhookUrl", e.target.value)}
                    placeholder="https://discord.com/api/webhooks/..."
                    className="h-8 font-mono text-xs"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label className="text-xs">Content</Label>
                  <textarea
                    value={(config.content as string) || ""}
                    onChange={(e) => updateConfig("content", e.target.value)}
                    placeholder="Discord update: {{ $json }}"
                    rows={3}
                    className="w-full rounded-md border border-input bg-background p-2 text-xs outline-none focus-visible:border-ring"
                  />
                </div>
              </div>
            )}

            {node.type === "webhook_response" && (
              <div className="space-y-3">
                <div className="space-y-1.5">
                  <Label className="text-xs">Status Code</Label>
                  <Input
                    type="number"
                    value={Number(config.statusCode) || 200}
                    onChange={(e) => updateConfig("statusCode", Number(e.target.value))}
                    className="h-8 font-mono text-xs"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label className="text-xs">Response Body</Label>
                  <textarea
                    value={
                      typeof config.body === "object"
                        ? JSON.stringify(config.body, null, 2)
                        : (config.body as string) || ""
                    }
                    onChange={(e) => {
                      try {
                        const parsed = JSON.parse(e.target.value);
                        updateConfig("body", parsed);
                      } catch {
                        updateConfig("body", e.target.value);
                      }
                    }}
                    placeholder={'{\n  "ok": true,\n  "result": "{{ $json }}"\n}'}
                    rows={5}
                    className="w-full rounded-md border border-input bg-background p-2 font-mono text-xs outline-none focus-visible:border-ring"
                  />
                </div>
              </div>
            )}

            {/* Reliability: retries + error handling (every non-trigger step) */}
            {def.category !== "trigger" && (
              <div className="space-y-3 rounded-lg border border-border p-3" data-testid="reliability-settings">
                <p className="font-semibold text-foreground">Retries &amp; errors</p>
                <div className="grid grid-cols-3 gap-2">
                  <div className="space-y-1">
                    <Label className="text-[11px]">Attempts</Label>
                    <Input
                      type="number"
                      min={1}
                      max={10}
                      aria-label="Retry attempts"
                      value={String(retryCfg.maxAttempts ?? 1)}
                      onChange={(e) => updateRetry("maxAttempts", Math.min(10, Math.max(1, Number(e.target.value) || 1)))}
                      className="h-8 text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">Delay (ms)</Label>
                    <Input
                      type="number"
                      min={0}
                      aria-label="Retry delay ms"
                      value={String(retryCfg.delayMs ?? 1000)}
                      onChange={(e) => updateRetry("delayMs", Math.max(0, Number(e.target.value) || 0))}
                      className="h-8 text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">Backoff ×</Label>
                    <Input
                      type="number"
                      min={1}
                      step={0.5}
                      aria-label="Retry backoff factor"
                      value={String(retryCfg.backoffFactor ?? 2)}
                      onChange={(e) => updateRetry("backoffFactor", Math.max(1, Number(e.target.value) || 1))}
                      className="h-8 text-xs"
                    />
                  </div>
                </div>
                <div className="space-y-1">
                  <Label className="text-[11px]">When this step still fails</Label>
                  <select
                    aria-label="On error"
                    value={(config.onError as string) || "fail"}
                    onChange={(e) => updateConfig("onError", e.target.value)}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
                  >
                    <option value="fail">Stop the workflow (default)</option>
                    <option value="continue">Continue with the error as output</option>
                    <option value="branch">Follow the “On error” branch</option>
                  </select>
                </div>
              </div>
            )}
          </div>
        ) : (
          /* Execution Result Tab */
          <div className="space-y-3 text-xs">
            {!executionResult ? (
              <div className="p-4 text-center text-muted-foreground">
                <p>No execution data for this node yet.</p>
                <p className="mt-1 text-[11px]">Click "Test Workflow" in the toolbar to run.</p>
              </div>
            ) : (
              <div className="space-y-4 min-w-0">
                <div
                  className={cn(
                    "flex items-center justify-between rounded-xl border p-3 text-xs",
                    executionResult.status === "success" &&
                      "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400",
                    executionResult.status === "failed" &&
                      "border-destructive/30 bg-destructive/10 text-destructive",
                    executionResult.status === "running" &&
                      "border-blue-500/30 bg-blue-500/10 text-blue-500"
                  )}
                >
                  <div className="flex items-center gap-2">
                    {executionResult.status === "success" && <CheckCircle2 className="size-4 text-emerald-500" />}
                    {executionResult.status === "failed" && <AlertCircle className="size-4 text-destructive" />}
                    {executionResult.status === "running" && <Loader2 className="size-4 animate-spin text-blue-500" />}
                    <span className="font-semibold capitalize">{executionResult.status}</span>
                  </div>
                  <span className="font-mono text-[11px] text-muted-foreground">
                    Duration: {executionResult.durationMs}ms
                  </span>
                </div>

                {executionResult.error && (
                  <div className="rounded-xl border border-destructive/30 bg-destructive/10 p-3 text-destructive text-[11px]">
                    <span className="font-semibold">Execution Error:</span> {executionResult.error}
                  </div>
                )}

                <PayloadViewer
                  title="Node Output Payload"
                  data={executionResult.output}
                  defaultMode="rich"
                />

                {executionResult.input !== undefined && (
                  <PayloadViewer
                    title="Node Input Payload"
                    data={executionResult.input}
                    defaultMode="rich"
                  />
                )}
              </div>
            )}
          </div>
        )}
      </div>
    </aside>
  );
}
