import { HelpCircleIcon, Key01Icon, PlayIcon, Shield01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Request } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestDescription,
  AgentRequestTitle,
} from "@/components/agent-request";
import { t } from "../shared/messages.ts";

import { GuestAttribution } from "./GuestAttribution.tsx";

export const permissionIcon = <HugeiconsIcon icon={Shield01Icon} strokeWidth={2} />;
export const questionsIcon = <HugeiconsIcon icon={HelpCircleIcon} strokeWidth={2} />;
export const secretIcon = <HugeiconsIcon icon={Key01Icon} strokeWidth={2} />;
export const startIcon = <HugeiconsIcon icon={PlayIcon} strokeWidth={2} />;

// shownFirst is the request the reader answers now: commands to allow
// before questions, each in the order asked.
export function shownFirst(requests: Request[]): Request | undefined {
  return requests.find((r) => r.kind.case === "permission") ?? requests[0];
}

// requestsStatus says what waits for the reader, over the request.
export function requestsStatus(requests: Request[]): string {
  const permissions = requests.filter((r) => r.kind.case === "permission").length;
  if (permissions > 1) return t("request.waitingCount", { n: permissions });
  return permissions ? t("request.needsApproval") : t("request.forYou");
}

// UnknownRequest stands in the card's place for a request of a kind this
// page is too old to show: it is answered from a page that knows it.
export function UnknownRequest() {
  return (
    <AgentRequest icon={questionsIcon}>
      <AgentRequestTitle>{t("request.unknown")}</AgentRequestTitle>
      <AgentRequestDescription>{t("request.unknownHint")}</AgentRequestDescription>
    </AgentRequest>
  );
}

// RequestWaiting is the request's row in the conversation while its card
// stands in the composer's place.
export function RequestWaiting({ request }: { request: Request }) {
  const k = request.kind;
  return (
    <AgentRequest
      icon={
        k.case === "permission"
          ? permissionIcon
          : k.case === "start"
            ? startIcon
            : k.case === "secret"
              ? secretIcon
              : questionsIcon
      }
      waiting={{
        summary: (
          <span className="inline-flex min-w-0 flex-wrap items-center gap-1">
            <GuestAttribution guest={request.guest} />
            {k.case === "permission"
              ? `${t("request.permission", { tool: k.value.tool })} ${k.value.title}`
              : k.case === "start"
                ? t("request.start", { title: k.value.choice?.title ?? "" })
                : k.case === "secret"
                  ? t("secret.title", { label: k.value.label })
                  : k.case === "questions"
                    ? k.value.questions.length > 1
                      ? t("request.questions", { n: k.value.questions.length })
                      : t("request.question")
                    : t("request.unknown")}
          </span>
        ),
        meta: t("request.waiting"),
      }}
    />
  );
}
