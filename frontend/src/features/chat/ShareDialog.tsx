import { useEffect, useState } from "react";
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
import { cleanConversationTitle } from "@/lib/utils";
import { useShareConversation, useShareState, useUnshareConversation } from "./useShare";

interface Props {
  conversation: { id: string; title: string } | null;
  onOpenChange: (open: boolean) => void;
}

export function ShareDialog({ conversation, onOpenChange }: Props) {
  const [freshToken, setFreshToken] = useState<string | null>(null);
  const [expiry, setExpiry] = useState("0");
  const [password, setPassword] = useState("");
  const state = useShareState(conversation?.id ?? null);
  const share = useShareConversation();
  const unshare = useUnshareConversation();

  useEffect(() => {
    if (conversation === null) {
      setFreshToken(null);
      setPassword("");
      setExpiry("0");
    }
  }, [conversation]);

  const link = freshToken === null ? null : `${window.location.origin}/s/${freshToken}`;

  async function copyLink() {
    if (!link) return;
    try {
      await navigator.clipboard.writeText(link);
      toast.success("Link copied");
    } catch {
      toast.error("Could not copy the link");
    }
  }

  function createLink() {
    if (!conversation) return;
    share.mutate(
      { id: conversation.id, expiresInDays: Number(expiry), password: password || undefined },
      {
        onSuccess: (res) => {
          if (res.token) setFreshToken(res.token);
          else void state.refetch();
        },
        onError: () => toast.error("Could not share this conversation"),
      },
    );
  }

  function revoke() {
    if (!conversation) return;
    unshare.mutate(conversation.id, {
      onSuccess: () => {
        setFreshToken(null);
        toast.success("Link revoked");
      },
      onError: () => toast.error("Could not revoke the link"),
    });
  }

  const shared = freshToken !== null || state.data?.shared === true;
  const passwordTooShort = password.length > 0 && password.length < 4;
  const busy = share.isPending || unshare.isPending || state.isLoading;

  return (
    <Dialog open={conversation !== null} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Share{conversation ? ` “${cleanConversationTitle(conversation.title)}”` : ""}</DialogTitle>
          <DialogDescription>Anyone with the link can read this conversation.</DialogDescription>
        </DialogHeader>
        {link !== null ? (
          <div className="flex items-center gap-2">
            <Input readOnly value={link} aria-label="Share link" onFocus={(e) => e.target.select()} />
            <Button variant="outline" onClick={() => void copyLink()}>
              Copy
            </Button>
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">
            {state.data?.shared === true
              ? "This conversation already has an active link. Revoke it and share again to rotate the link."
              : "Create a public read-only link to this conversation."}
          </p>
        )}
        {link !== null || state.data?.shared === true ? (
          <p className="text-xs text-muted-foreground">
            {state.data?.expired
              ? "This link has expired. Revoke it to create a new one."
              : state.data?.expiresAt
                ? `Expires ${new Date(state.data.expiresAt).toLocaleDateString()}.`
                : "Never expires."}
            {state.data?.passwordProtected ? " Password protected." : ""}
          </p>
        ) : (
          <div className="grid gap-2 sm:grid-cols-2">
            <label className="space-y-1 text-xs">
              <span>Expires</span>
              <select
                className="h-9 w-full rounded-md border bg-background px-2 text-sm"
                value={expiry}
                onChange={(e) => setExpiry(e.target.value)}
              >
                <option value="0">Never</option>
                <option value="1">In 1 day</option>
                <option value="7">In 7 days</option>
                <option value="30">In 30 days</option>
              </select>
            </label>
            <label className="space-y-1 text-xs">
              <span>Password (optional)</span>
              <Input
                type="password"
                autoComplete="new-password"
                minLength={4}
                maxLength={72}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </label>
          </div>
        )}
        <DialogFooter>
          {shared && (
            <Button variant="destructive" disabled={busy} onClick={revoke}>
              {unshare.isPending ? "Revoking…" : "Revoke link"}
            </Button>
          )}
          {!shared && (
            <Button variant="brand" disabled={busy || passwordTooShort} onClick={createLink}>
              {share.isPending ? "Sharing…" : "Create link"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
