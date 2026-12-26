import type { Remote } from "@openvandra/keywire/state";
import { answerReview, type Review } from "@vandra/app";
import { useState } from "react";
import {
  AgentRequest,
  AgentRequestContent,
  AgentRequestFooter,
  AgentRequestTitle,
} from "@/components/agent-request";
import { Chip, ChipList } from "@/components/chip";
import { Button } from "@/components/ui/button";
import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block";
import { t } from "../shared/messages.ts";
import { PrivateRequestError } from "../shared/PrivateError.tsx";
import { GuestName } from "./GuestName.tsx";
import { permissionIcon } from "./Requests.tsx";
export function ReviewWaiting({ review }: { review: Review }) {
  return (
    <AgentRequest
      icon={permissionIcon}
      waiting={{
        summary: (
          <GuestName
            name={t("sharing.reviewWaiting", { name: review.guest?.name || t("share.guest") })}
            anonymous={review.guest?.anonymous ?? false}
          />
        ),
        meta: t("request.waiting"),
      }}
    />
  );
}
export function ReviewRequest({ review, client }: { review: Review; client: Remote }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const answer = async (allow: boolean) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const out = await answerReview(client, review.id, allow);
      if (!out.accepted) setError(t("command.rejected", { message: out.message }));
    } catch (e) {
      setError(t("share.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  return (
    <AgentRequest icon={permissionIcon}>
      <AgentRequestTitle>
        <GuestName
          name={t("sharing.reviewTitle", { name: review.guest?.name || t("share.guest") })}
          anonymous={review.guest?.anonymous ?? false}
        />
      </AgentRequestTitle>
      <AgentRequestContent>
        <CodeBlock size="sm">
          <CodeBlockContent wrap>{review.text}</CodeBlockContent>
        </CodeBlock>
        {review.attachments.length > 0 && (
          <ChipList>
            {review.attachments.map((a) => (
              <li key={a.blob}>
                <Chip>{a.name}</Chip>
              </li>
            ))}
          </ChipList>
        )}
      </AgentRequestContent>
      {error && <PrivateRequestError>{error}</PrivateRequestError>}
      <AgentRequestFooter>
        <Button variant="ghost" size="sm" disabled={busy} onClick={() => void answer(false)}>
          {t("sharing.refuse")}
        </Button>
        <Button size="sm" disabled={busy} onClick={() => void answer(true)}>
          {t("sharing.allow")}
        </Button>
      </AgentRequestFooter>
    </AgentRequest>
  );
}
