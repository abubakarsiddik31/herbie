import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { ApiError, apiFetch } from "@/lib/api";
import { useAuth } from "@/stores/auth";
import { Input } from "@/components/ui/input";
import { useForkShared } from "@/features/chat/useImport";
import type { SharedThread } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { BrandMark } from "@/components/BrandMark";
import { HarveyAvatar } from "@/components/HarveyAvatar";
import { StreamingText } from "@/components/ai/StreamingText";
import { extractCitationsFromContent } from "@/features/chat/citations";

export function SharedPage() {
  const { token } = useParams();
  const navigate = useNavigate();
  const loggedIn = useAuth((s) => s.accessToken) !== null;
  const fork = useForkShared();
  const [password, setPassword] = useState("");
  const [submitted, setSubmitted] = useState("");
  const thread = useQuery({
    queryKey: ["shared", token, submitted],
    queryFn: () =>
      apiFetch<SharedThread>(`/api/shared/${token}`, {
        headers: submitted ? { "X-Share-Password": submitted } : undefined,
      }),
    retry: false,
  });

  function forkThread() {
    fork.mutate(
      { token: token ?? "", password: submitted || undefined },
      {
        onSuccess: (conv) => navigate(`/chat/${conv.id}`),
        onError: () => toast.error("Could not fork this conversation"),
      },
    );
  }

  if (
    thread.error instanceof ApiError &&
    (thread.error.code === "password_required" || thread.error.code === "invalid_password")
  ) {
    return (
      <div className="flex min-h-svh items-center justify-center p-4">
        <form
          className="w-full max-w-sm space-y-3 text-center"
          onSubmit={(e) => {
            e.preventDefault();
            setSubmitted(password);
          }}
        >
          <h1 className="text-2xl font-semibold">Password required</h1>
          <p className="text-sm text-muted-foreground">
            {thread.error.code === "invalid_password"
              ? "Incorrect password. Try again."
              : "Enter the password to view this conversation."}
          </p>
          <Input
            type="password"
            aria-label="Share password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoFocus
          />
          <Button type="submit" disabled={password === ""}>
            Unlock
          </Button>
        </form>
      </div>
    );
  }

  if (thread.isPending) {
    return (
      <div className="mx-auto max-w-3xl space-y-4 p-6">
        <div className="h-7 w-1/2 animate-pulse rounded-md bg-muted" />
        {[0, 1, 2].map((i) => (
          <div key={i} className="h-20 animate-pulse rounded-xl bg-muted" />
        ))}
      </div>
    );
  }

  if (thread.isError || !thread.data) {
    return (
      <div className="flex min-h-svh items-center justify-center p-4">
        <div className="max-w-sm space-y-3 text-center">
          <h1 className="text-2xl font-semibold">Link unavailable</h1>
          <p className="text-sm text-muted-foreground">
            This shared conversation does not exist or its link was revoked.
          </p>
          <Button asChild>
            <Link to="/">Open Herbie</Link>
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-3xl px-4 pt-6 pb-16">
      <header className="mb-6 flex items-center gap-2 border-b pb-4">
        <BrandMark className="size-7" />
        <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">
          {thread.data.title || "Shared conversation"}
        </h1>
        <Badge variant="outline">Shared · view-only</Badge>
        {loggedIn ? (
          <Button size="sm" disabled={fork.isPending} onClick={forkThread}>
            {fork.isPending ? "Forking…" : "Continue in my account"}
          </Button>
        ) : (
          <Button size="sm" variant="outline" asChild>
            <Link to="/login">Sign in to fork</Link>
          </Button>
        )}
      </header>
      <div className="space-y-5">
        {thread.data.messages.map((m) =>
          m.role === "user" ? (
            <div key={m.id} className="flex justify-end">
              <div className="max-w-[75%] space-y-1.5">
                {m.images && m.images.length > 0 && (
                  <div className="flex flex-wrap justify-end gap-1.5">
                    {m.images.map((img, idx) => (
                      <img
                        key={idx}
                        src={img.dataUrl}
                        alt="attachment"
                        className="max-h-48 max-w-[16rem] rounded-xl border object-cover shadow-sm"
                      />
                    ))}
                  </div>
                )}
                {m.content && (
                  <div className="rounded-2xl rounded-br-md bg-primary px-4 py-2.5 whitespace-pre-wrap text-primary-foreground text-sm shadow-sm">
                    {m.content}
                  </div>
                )}
              </div>
            </div>
          ) : (
            <div key={m.id} className="flex gap-2.5">
              <HarveyAvatar className="mt-0.5 size-7.5 shrink-0" />
              <div className="min-w-0 flex-1 space-y-1 pt-0.5">
                {(() => {
                  const activeSources =
                    m.sources && m.sources.length > 0
                      ? m.sources
                      : extractCitationsFromContent(m.content);
                  return (
                    <StreamingText
                      content={m.content}
                      streaming={false}
                      untrusted
                      citations={
                        activeSources.length > 0 ? { sources: activeSources } : undefined
                      }
                    />
                  );
                })()}
                {m.truncated && (
                  <Badge variant="outline" className="text-muted-foreground text-xs">
                    stopped early
                  </Badge>
                )}
              </div>
            </div>
          ),
        )}
      </div>
    </div>
  );
}
