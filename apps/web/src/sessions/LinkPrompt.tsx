import { Link01Icon, LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { API, command, type Prompt } from "@vandra/app";
import { useEffect, useState } from "react";
import {
  AgentRequest,
  AgentRequestDescription,
  AgentRequestFooter,
  AgentRequestTitle,
} from "@/components/agent-request";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { t } from "../shared/messages.ts";
import { PrivateRequestError } from "../shared/PrivateError.tsx";
import { useNow } from "./BackgroundWorkButton.tsx";
import { linkRefused, openable, stillOffered, timeLeft, wonLink } from "./linkPrompt.ts";

// LinkPrompt shows, outside the composer, a link the agent offers without
// waiting: its title, its real host apart, why, and how long it stays.
// Answering open goes to the Node first; only once the Node records this
// device's answer as the one that won (opened) is the link given, to open
// with a tap of its own, and put away after.
export function LinkPrompt({
  prompt,
  ownKey,
  client,
  onPutAway,
}: {
  prompt: Prompt;
  ownKey: string;
  client: Pick<Remote, "command" | "query">;
  onPutAway: () => void;
}) {
  const now = useNow(!prompt.closed);
  const [sending, setSending] = useState(false);
  const [refused, setRefused] = useState(false);
  const [error, setError] = useState("");
  const [check, setCheck] = useState<"waiting" | "confirmed" | "unavailable" | "failed">("waiting");
  const atZero = !prompt.closed && now >= Number(prompt.expiresMs);
  useEffect(() => {
    if (!atZero || refused || check !== "waiting") return;
    const controller = new AbortController();
    const { signal } = controller;
    void stillOffered(client, prompt.sessionId, prompt.id, signal).then(
      (pending) => {
        if (!signal.aborted) setCheck(pending ? "confirmed" : "unavailable");
      },
      () => {
        if (!signal.aborted) setCheck("failed");
      },
    );
    return () => controller.abort();
  }, [client, prompt.id, prompt.sessionId, atZero, refused, check]);
  const disabled = sending || refused || (atZero && check !== "confirmed");
  if (prompt.kind.case !== "link") return null;
  const link = prompt.kind.value;
  // A link the browser would not open as shown is not answered "open":
  // that would use it up.
  const usable = openable(link.url, link.host);
  const won = wonLink(prompt, ownKey);
  const answer = async (action: "open" | "dismiss") => {
    setSending(true);
    setError("");
    try {
      await command(client, API.promptAnswer, { prompt: prompt.id, action });
    } catch (err) {
      setRefused(linkRefused(err));
      setError(
        t("command.rejected", { message: err instanceof Error ? err.message : String(err) }),
      );
    } finally {
      setSending(false);
    }
  };
  return (
    <AgentRequest collapsible={false} icon={<HugeiconsIcon icon={Link01Icon} strokeWidth={2} />}>
      <AgentRequestTitle className="flex flex-wrap items-center gap-2">
        {link.title}
        <Badge variant="outline">
          {usable?.startsWith("http://") ? `http://${link.host}` : link.host}
        </Badge>
      </AgentRequestTitle>
      {link.reason && (
        <AgentRequestDescription className="min-w-0 wrap-anywhere whitespace-pre-wrap">
          {link.reason}
        </AgentRequestDescription>
      )}
      {error && <PrivateRequestError>{error}</PrivateRequestError>}
      <AgentRequestFooter>
        {prompt.closed ? (
          <>
            <Button size="sm" variant="ghost" onClick={onPutAway}>
              {t("prompt.done")}
            </Button>
            {won && (
              <Button
                size="sm"
                nativeButton={false}
                render={<a href={won} target="_blank" rel="noopener noreferrer" />}
              >
                <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} />
                {t("prompt.openHost", { host: link.host })}
              </Button>
            )}
          </>
        ) : (
          <>
            {atZero && check === "failed" && !refused ? (
              <Button size="sm" variant="ghost" onClick={() => setCheck("waiting")}>
                {t("retry.now")}
              </Button>
            ) : (
              check !== "confirmed" && (
                <span className="text-muted-foreground tabular-nums">
                  {timeLeft(prompt.expiresMs, now)}
                </span>
              )
            )}
            <Button
              size="sm"
              variant="ghost"
              disabled={disabled}
              onClick={() => void answer("dismiss")}
            >
              {t("prompt.dismiss")}
            </Button>
            <Button size="sm" disabled={disabled || !usable} onClick={() => void answer("open")}>
              {sending && <Spinner />}
              {t("prompt.open")}
            </Button>
          </>
        )}
      </AgentRequestFooter>
    </AgentRequest>
  );
}
