import { LinkSquare02Icon, ViewIcon, ViewOffIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { type AppCommands, giveSecret, type Request } from "@vandra/app";
import { useId, useState } from "react";
import {
  AgentRequest,
  AgentRequestContent,
  AgentRequestDescription,
  AgentRequestFooter,
  AgentRequestTitle,
} from "@/components/agent-request";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
  InputGroupTextarea,
} from "@/components/ui/input-group";
import { t } from "../shared/messages.ts";
import { PrivateError, PrivateRequestError } from "../shared/PrivateError.tsx";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { secretIcon } from "./Requests.tsx";
import { secretPage, secretProblem, secretsReady } from "./secretRequest.ts";

// A field of several lines, as a private key, is shown as typed: a
// textarea cannot hide what it holds.
const visibleAlways = (f: { shown: boolean; multiline: boolean }) => f.shown || f.multiline;

// Password managers are told to leave these fields alone: the value is
// the agent's to use once, not a login of this page's.
const unsaved = {
  autoComplete: "off",
  autoCorrect: "off",
  autoCapitalize: "off",
  spellCheck: false,
  "data-1p-ignore": true,
  "data-lpignore": "true",
  "data-bwignore": true,
  "data-form-type": "other",
} as const;

// SecretRequest asks the reader for values only they have. They go to the
// Node alone, by command "request.answerSecret", which keeps them in files
// the session's commands read; never into the conversation or any state
// the page keeps.
export function SecretRequest({
  request,
  commands,
  client,
}: {
  request: Request;
  commands: AppCommands;
  client: Pick<Remote, "command">;
}) {
  const id = useId();
  const [values, setValues] = useState<Record<string, string>>({});
  const [shown, setShown] = useState<Record<string, boolean>>({});
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  if (request.kind.case !== "secret") return null;
  const card = request.kind.value;
  const page = secretPage(card.url);
  const ready = secretsReady(card.fields, values);

  const save = async () => {
    if (!ready || sending) return;
    const given = values;
    // Cleared first, so that the browser offers to save nothing.
    setValues({});
    setSending(true);
    setError("");
    try {
      await giveSecret(client, request.id, given);
    } catch (err) {
      setValues(given);
      setError(
        t("command.rejected", { message: err instanceof Error ? err.message : String(err) }),
      );
    } finally {
      setSending(false);
    }
  };
  const decline = async () => {
    const out = await commands.answer(request.id, "decline");
    if (!out.accepted) setError(t("command.rejected", { message: out.message }));
  };

  return (
    <AgentRequest icon={secretIcon}>
      <AgentRequestTitle className="flex flex-wrap items-center gap-2">
        {t("secret.title", { label: card.label })}
        <GuestAttribution guest={request.guest} />
      </AgentRequestTitle>
      <AgentRequestDescription className="min-w-0 wrap-anywhere whitespace-pre-wrap">
        {card.reason}
      </AgentRequestDescription>
      <AgentRequestContent>
        <form
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <FieldGroup>
            {page && (
              <Button
                variant="outline"
                size="sm"
                className="self-start"
                render={<a href={page.href} target="_blank" rel="noopener noreferrer" />}
              >
                <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} />
                {t("secret.open", { host: page.host })}
              </Button>
            )}
            {card.fields.map((f) => {
              const value = values[f.name] ?? "";
              const problem = value === "" ? undefined : secretProblem(f, value);
              const visible = visibleAlways(f) || shown[f.name];
              const control = {
                id: `${id}-${f.name}`,
                name: `${id}-${f.name}`,
                value,
                disabled: sending,
                "aria-invalid": problem ? true : undefined,
                onChange: (e: { target: { value: string } }) =>
                  setValues((v) => ({ ...v, [f.name]: e.target.value })),
                ...unsaved,
              };
              return (
                <Field key={f.name} data-invalid={problem ? true : undefined}>
                  <FieldLabel htmlFor={control.id}>{f.label}</FieldLabel>
                  <InputGroup>
                    {f.multiline ? (
                      <InputGroupTextarea {...control} rows={4} />
                    ) : (
                      <InputGroupInput {...control} type={visible ? "text" : "password"} />
                    )}
                    {!visibleAlways(f) && (
                      <InputGroupAddon align="inline-end">
                        <InputGroupButton
                          size="icon-xs"
                          aria-label={visible ? t("secret.hide") : t("secret.show")}
                          onClick={() => setShown((s) => ({ ...s, [f.name]: !visible }))}
                        >
                          <HugeiconsIcon icon={visible ? ViewOffIcon : ViewIcon} strokeWidth={2} />
                        </InputGroupButton>
                      </InputGroupAddon>
                    )}
                  </InputGroup>
                  {problem && problem !== "empty" && (
                    <PrivateError>{t(`secret.${problem}`)}</PrivateError>
                  )}
                </Field>
              );
            })}
            <FieldDescription>
              {t(card.reference ? "secret.reference" : "secret.private")}
            </FieldDescription>
          </FieldGroup>
        </form>
      </AgentRequestContent>
      {error && <PrivateRequestError>{error}</PrivateRequestError>}
      <AgentRequestFooter>
        <Button size="sm" variant="ghost" disabled={sending} onClick={() => void decline()}>
          {t("secret.decline")}
        </Button>
        <Button size="sm" disabled={!ready || sending} onClick={() => void save()}>
          {t("secret.save")}
        </Button>
      </AgentRequestFooter>
    </AgentRequest>
  );
}
