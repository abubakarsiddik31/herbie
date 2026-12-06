import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  Bot,
  Coins,
  GitBranch,
  Globe,
  MessageSquare,
  Newspaper,
  Webhook,
  Workflow as WorkflowIcon,
  type LucideIcon,
} from "lucide-react";
import { apiFetch } from "@/lib/api";
import { browserTimezone } from "@/lib/timezones";
import type { Workflow, WorkflowEdge, WorkflowNode } from "@/lib/types";

export interface WorkflowTemplateNeed {
  label: string;
  available: boolean;
  /** What to set up when unavailable. */
  needs?: string;
}

export interface WorkflowTemplate {
  id: string;
  title: string;
  category: string;
  tagline: string;
  description: string;
  /** Lucide component name; map it with workflowTemplateIcon. */
  icon: string;
  badge: string;
  triggerType: string;
  exposeAsTool?: boolean;
  toolName?: string;
  toolDescription?: string;
  nodes: WorkflowNode[];
  edges: WorkflowEdge[];
  needs: WorkflowTemplateNeed[];
  /** The user's existing workflow made from this template, or null. */
  workflow: { id: string; name: string } | null;
}

export interface WorkflowTemplatesResponse {
  templates: WorkflowTemplate[];
  count: number;
}

export interface InstantiateWorkflowTemplateResponse {
  /** False when the user already had a workflow from this template. */
  created: boolean;
  workflow: Workflow;
}

const TEMPLATE_ICONS: Record<string, LucideIcon> = {
  Activity,
  Bot,
  Coins,
  GitBranch,
  Globe,
  MessageSquare,
  Newspaper,
  Webhook,
};

/** Maps a catalog icon name to its Lucide component. */
export function workflowTemplateIcon(icon: string): LucideIcon {
  return TEMPLATE_ICONS[icon] ?? WorkflowIcon;
}

export function useWorkflowTemplates() {
  return useQuery({
    queryKey: ["workflow-templates"],
    queryFn: async () => {
      const data = await apiFetch<WorkflowTemplatesResponse>("/api/workflow-templates");
      return data.templates ?? [];
    },
  });
}

export function useInstantiateWorkflowTemplate() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      name,
      description,
    }: {
      id: string;
      name?: string;
      description?: string;
    }) =>
      apiFetch<InstantiateWorkflowTemplateResponse>(
        `/api/workflow-templates/${encodeURIComponent(id)}/instantiate`,
        { method: "POST", json: { name, description, timezone: browserTimezone() } },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["workflows"] });
      void queryClient.invalidateQueries({ queryKey: ["workflow-templates"] });
    },
  });
}
