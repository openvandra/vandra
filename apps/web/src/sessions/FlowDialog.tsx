import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { Cancel01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { newId, type Session } from "@vandra/app";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { FlowRunList } from "./FlowRunList.tsx";
import { type FlowTemplate, loadFlow, maxSteps, saveFlow, validFlow } from "./flow.ts";
import { flowRun, uncertainCode } from "./startConversation.ts";

export function FlowDialog({
  client,
  sessions,
  openRun,
  target,
  reason,
  start,
  close,
}: {
  client: Remote;
  sessions: readonly Session[];
  openRun: (id: string) => void;
  target: string;
  reason: string;
  start: (
    run: ReturnType<typeof flowRun>,
    prompts: string[],
    pauseBefore: number[],
  ) => Promise<CommandOutcome>;
  close: () => void;
}) {
  const [attempt] = useState(() => flowRun(newId()));
  const [saved, setSaved] = useState(loadFlow);
  const [steps, setSteps] = useState(saved?.prompts ?? ["", "", ""]);
  const [pauseBefore, setPauseBefore] = useState<number[]>(saved?.pauseBefore ?? []);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  if (useMasking()) return null;
  const valid = validFlow(steps);
  const unchanged =
    saved?.prompts.length === steps.length &&
    steps.every((text, i) => text === saved.prompts[i]) &&
    saved.pauseBefore.length === pauseBefore.length &&
    pauseBefore.every((n) => saved.pauseBefore.includes(n));
  function save(template: FlowTemplate | null) {
    if (!saveFlow(template)) {
      setError(t("flow.storage"));
      return;
    }
    setSaved(template);
    setError("");
  }
  async function run() {
    setPending(true);
    setError("");
    try {
      const outcome = await start(attempt, steps, pauseBefore);
      if (outcome.accepted) close();
      else
        setError(
          outcome.code === uncertainCode ? t("draft.uncertain") : outcome.message || outcome.code,
        );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) close();
      }}
    >
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <div className="flex items-center justify-between gap-2">
            <DialogTitle>{t("flow.title")}</DialogTitle>
            {!pending && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("flow.close")}
                onClick={close}
              >
                <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
              </Button>
            )}
          </div>
          <DialogDescription className="break-words">
            {t("flow.description", { target })}
          </DialogDescription>
        </DialogHeader>
        <DialogBody className="flex flex-col gap-3">
          <FlowRunList client={client} sessions={sessions} disabled={pending} openRun={openRun} />
          {steps.map((text, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: Only the last step can be added or removed.
            <Field key={i}>
              <FieldLabel htmlFor={`flow-${i}`}>{t("flow.step", { n: i + 1 })}</FieldLabel>
              <Textarea
                id={`flow-${i}`}
                disabled={pending}
                maxLength={65536}
                value={text}
                onChange={(e) => setSteps(steps.map((s, j) => (i === j ? e.target.value : s)))}
              />
              {i > 0 && (
                <FieldLabel>
                  <Checkbox
                    disabled={pending}
                    checked={pauseBefore.includes(i + 1)}
                    onCheckedChange={(checked) =>
                      setPauseBefore(
                        checked ? [...pauseBefore, i + 1] : pauseBefore.filter((n) => n !== i + 1),
                      )
                    }
                  />
                  {t("flow.pause")}
                </FieldLabel>
              )}
            </Field>
          ))}
          <div className="flex gap-2">
            <Button
              variant="outline"
              size="sm"
              disabled={pending || steps.length === maxSteps}
              onClick={() => setSteps([...steps, ""])}
            >
              {t("flow.add")}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={pending || steps.length === 2}
              onClick={() => {
                setSteps(steps.slice(0, -1));
                setPauseBefore(pauseBefore.filter((n) => n < steps.length));
              }}
            >
              {t("flow.remove")}
            </Button>
          </div>
          {steps.every((text) => text.trim()) && !valid && (
            <PrivateError>{t("flow.limit")}</PrivateError>
          )}
          {(error || reason) && <PrivateError>{error || reason}</PrivateError>}
        </DialogBody>
        <DialogFooter>
          {saved && (
            <Button variant="ghost" disabled={pending} onClick={() => save(null)}>
              {t("flow.forget")}
            </Button>
          )}
          <Button
            variant="outline"
            disabled={pending || !valid || unchanged}
            onClick={() => save({ prompts: steps, pauseBefore })}
          >
            {unchanged ? t("flow.saved") : t("dialog.save")}
          </Button>
          <Button disabled={pending || !valid || !!reason} onClick={run}>
            {t("flow.run")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
