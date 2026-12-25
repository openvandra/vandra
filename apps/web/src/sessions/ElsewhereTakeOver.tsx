import type { CommandOutcome } from "@openvandra/keywire/state";
import type { Elsewhere } from "@vandra/app";
import { useState } from "react";
import { AgentRequest, AgentRequestFooter, AgentRequestTitle } from "@/components/agent-request";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { t } from "../shared/messages.ts";
import { PrivateRequestError } from "../shared/PrivateError.tsx";

// ElsewhereTakeOver stands in the composer's place while a process outside
// the Node runs the conversation: where it runs, and taking it over here.
export function ElsewhereTakeOver({
  elsewhere,
  onTakeOver,
}: {
  elsewhere: Elsewhere;
  onTakeOver: () => Promise<CommandOutcome>;
}) {
  const [taking, setTaking] = useState(false);
  const [error, setError] = useState("");
  const where = elsewhere.terminal ? "terminal" : "app";
  const take = async () => {
    setTaking(true);
    setError("");
    const out = await onTakeOver();
    // Accepted, it stays taking until the Node no longer shows the
    // conversation elsewhere, which unmounts this.
    if (!out.accepted) {
      setTaking(false);
      setError(t("command.rejected", { message: out.message }));
    }
  };
  // A notice of one action in the composer's place: taking it over.
  return (
    <AgentRequest
      collapsible={false}
      icon={
        <StatusMark
          tone={elsewhere.busy ? "info" : "neutral"}
          busy={elsewhere.busy}
          label={t(elsewhere.busy ? "elsewhere.busy" : "elsewhere.idle")}
        />
      }
    >
      <AgentRequestTitle>
        {t(elsewhere.busy ? `elsewhere.${where}Busy` : `elsewhere.${where}Idle`)}
      </AgentRequestTitle>
      {error && <PrivateRequestError>{error}</PrivateRequestError>}
      <AgentRequestFooter>
        <Button size="sm" disabled={taking} onClick={() => void take()}>
          {taking && <Spinner />}
          {t("elsewhere.takeOver")}
        </Button>
      </AgentRequestFooter>
    </AgentRequest>
  );
}
