import type { AppCommands, Request } from "@vandra/app";
import { useRef, useState } from "react";
import {
  AgentRequest,
  AgentRequestContent,
  AgentRequestDescription,
  AgentRequestError,
  AgentRequestFooter,
  AgentRequestTitle,
} from "@/components/agent-request";
import { ToolCallData } from "@/components/tool-call-data";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { t } from "../shared/messages.ts";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { Markdown } from "./Markdown.tsx";
import { chosenOption, optionKey, useCardKeys } from "./promptKeys.ts";
import { permissionIcon } from "./Requests.tsx";

// PermissionRequest shows what the agent asks to do and answers with one of
// the agent's own options; the first is the agent's suggested one.
export function PermissionRequest({
  request,
  commands,
}: {
  request: Request;
  commands: AppCommands;
}) {
  const [error, setError] = useState("");
  const card = useRef<HTMLDivElement>(null);
  const sent = useRef(false);
  // The agent's suggested option is first; the default goes last.
  const options = request.kind.case === "permission" ? request.kind.value.options.toReversed() : [];
  const answer = async (option: string) => {
    sent.current = true;
    const out = await commands.answer(request.id, option);
    if (!out.accepted) {
      sent.current = false;
      setError(t("command.rejected", { message: out.message }));
    }
  };
  useCardKeys(card, (event) => {
    const option =
      options[
        chosenOption(
          event.key,
          options.map((o) => o.kind),
        )
      ];
    if (!option || sent.current) return false;
    void answer(option.id);
    return true;
  });
  if (request.kind.case !== "permission") return null;
  const p = request.kind.value;
  return (
    <AgentRequest ref={card} icon={permissionIcon}>
      <AgentRequestTitle className="flex flex-wrap items-center gap-2">
        {t("request.permission", { tool: p.tool })}
        <GuestAttribution guest={request.guest} />
      </AgentRequestTitle>
      <AgentRequestDescription className="whitespace-pre-wrap">{p.title}</AgentRequestDescription>
      {(p.detail || p.inputTruncated || p.input !== "") && (
        <AgentRequestContent className="grid max-h-[min(--spacing(80),40dvh)] gap-3 overflow-y-auto overscroll-contain">
          {p.detail && <Markdown text={p.detail} streaming={false} />}
          {p.inputTruncated ? (
            <p className="text-sm text-muted-foreground">{t("request.truncated")}</p>
          ) : (
            p.input !== "" && (
              <ToolCallData
                value={p.input}
                language="json"
                title={t("tool.input")}
                labels={{
                  raw: t("tool.raw"),
                  copy: t("code.copy"),
                  copied: t("turn.copied"),
                  failed: t("copy.failed"),
                  empty: t("tool.empty"),
                }}
              />
            )
          )}
        </AgentRequestContent>
      )}
      {error && <AgentRequestError>{error}</AgentRequestError>}
      <AgentRequestFooter>
        {options.map((o, i, all) => (
          <Button
            key={o.id}
            size="sm"
            variant={i === all.length - 1 ? "default" : "ghost"}
            onClick={() => void answer(o.id)}
          >
            {o.label}
            {options.findIndex((x) => x.kind === o.kind) === i && optionKey(o.kind) && (
              <Kbd>{optionKey(o.kind)!.label}</Kbd>
            )}
          </Button>
        ))}
      </AgentRequestFooter>
    </AgentRequest>
  );
}
