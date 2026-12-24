import type { TurnOutcome } from "@vandra/app";
import type { ComponentProps, ReactNode } from "react";
import { MessageError } from "@/components/message-error";
import { Button } from "@/components/ui/button";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { moment } from "./moment.ts";
import { TurnRoute } from "./TurnRoute.tsx";
import type { ViaName } from "./turnVia.ts";

export function TurnFailure({
  outcome,
  onChooseModel,
  onResumeAtReset,
  onStop,
  title,
  via,
  ...props
}: Omit<ComponentProps<typeof MessageError>, "title" | "description"> & {
  title?: string;
  // via is where the failed turn's model requests left from, if bridged.
  via?: ViaName | undefined;
  outcome: Pick<TurnOutcome, "error" | "code" | "providerName"> &
    Partial<Pick<TurnOutcome, "limitResetMs">>;
  onChooseModel?: (() => void) | undefined;
  onResumeAtReset?: (() => void) | undefined;
  onStop?: (() => void) | undefined;
}) {
  const masked = useMasking();
  const provider = outcome.code === "provider_unavailable";
  const model = outcome.code === "model_unavailable";
  const bridge = outcome.code === "bridge_unavailable";
  const earlier = outcome.code === "earlier_work";
  const limited = outcome.code === "limit_reached" && !!outcome.limitResetMs;
  const recover =
    provider || model || bridge
      ? onChooseModel
      : earlier
        ? onStop
        : limited
          ? onResumeAtReset
          : undefined;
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
              : limited
                ? t("turn.limitReached", { at: moment(Number(outcome.limitResetMs)) })
                : earlier
                  ? t("turn.earlierWork")
                  : (title ?? t("turn.failed"))
      }
      description={withVia(
        provider
          ? outcome.providerName && <MaskedText value={outcome.providerName} />
          : earlier || model || bridge
            ? undefined
            : outcome.error && (
                <span className="wrap-anywhere whitespace-pre-wrap">
                  {privateText(outcome.error, masked)}
                </span>
              ),
        via,
      )}
      action={
        recover ? (
          <Button size="sm" variant="outline" onClick={recover}>
            {t(
              provider || model || bridge
                ? "turn.chooseModel"
                : limited
                  ? "turn.resumeAtReset"
                  : "turn.stopEarlierWork",
            )}
          </Button>
        ) : (
          props.action
        )
      }
    />
  );
}

// withVia says, under what a failure says, where its requests left from.
function withVia(said: ReactNode, via: ViaName | undefined): ReactNode {
  if (!via) return said;
  const where = (
    <>
      {t("turn.viaTooltip", { where: "" })}
      <TurnRoute via={via} />
    </>
  );
  return said ? (
    <>
      {said}
      <span className="block">{where}</span>
    </>
  ) : (
    where
  );
}
