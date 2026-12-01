import type { TurnOutcome } from "@vandra/app";
import type { ComponentProps } from "react";
import { MessageError } from "@/components/message-error";
import { Button } from "@/components/ui/button";
import { t } from "../shared/messages.ts";

export function TurnFailure({
  outcome,
  onChooseModel,
  onStop,
  title,
  ...props
}: Omit<ComponentProps<typeof MessageError>, "title" | "description"> & {
  title?: string;
  outcome: Pick<TurnOutcome, "error" | "code" | "providerName">;
  onChooseModel?: (() => void) | undefined;
  onStop?: (() => void) | undefined;
}) {
  const provider = outcome.code === "provider_unavailable";
  const model = outcome.code === "model_unavailable";
  const bridge = outcome.code === "bridge_unavailable";
  const earlier = outcome.code === "earlier_work";
  const recover = provider || model || bridge ? onChooseModel : earlier ? onStop : undefined;
  return (
    <MessageError
      {...props}
      title={
        model
          ? t("turn.modelUnavailable")
          : bridge
            ? t("turn.bridgeUnavailable")
            : provider
              ? t("turn.providerUnavailable")
              : earlier
                ? t("turn.earlierWork")
                : (title ?? t("turn.failed"))
      }
      description={
        provider
          ? outcome.providerName || undefined
          : earlier || model || bridge
            ? undefined
            : outcome.error && <span className="whitespace-pre-wrap">{outcome.error}</span>
      }
      action={
        recover ? (
          <Button size="sm" variant="outline" onClick={recover}>
            {t(provider || model || bridge ? "turn.chooseModel" : "turn.stopEarlierWork")}
          </Button>
        ) : (
          props.action
        )
      }
    />
  );
}
