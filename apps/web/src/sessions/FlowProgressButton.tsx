import { Task01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome } from "@openvandra/keywire/state";
import type { Item, SessionQueue, Turn } from "@vandra/app";
import { useId, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import {
  decisionError,
  flowCheckpoint,
  flowProgress,
  flowQueueWait,
  type StepDecision,
} from "./flowProgress.ts";

export function FlowProgressButton({
  queue,
  records,
  items,
  base,
  epoch,
  loadEarlier,
  loading,
  waitingTurn,
  idle,
  resume,
}: {
  queue: SessionQueue;
  records: Turn[];
  items: Item[];
  base: bigint;
  epoch: Uint8Array;
  loadEarlier: () => void;
  loading: boolean;
  waitingTurn: string;
  idle: boolean;
  resume: (entry: bigint, decision?: StepDecision) => Promise<CommandOutcome>;
}) {
  const [open, setOpen] = useState(false);
  const checkpoint = idle ? flowCheckpoint(queue) : undefined;
  const steps = open ? flowProgress(queue, records, items, base, epoch, waitingTurn) : [];
  const queueWait = open && flowQueueWait(queue);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={
          <Button
            variant="ghost"
            size={checkpoint === undefined ? "icon-sm" : "sm"}
            className="relative touch-target"
            aria-label={checkpoint === undefined ? t("flow.title") : t("flow.resume")}
          />
        }
      >
        <HugeiconsIcon icon={Task01Icon} strokeWidth={2} />
        {checkpoint !== undefined && <StatusMark tone="warning" label={t("flow.confirmation")} />}
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("flow.title")}</DialogTitle>
          <DialogDescription>
            {steps.some((step) => step.waiting === "decision")
              ? t("flow.decision")
              : queueWait === "capacity"
                ? t("flow.capacity")
                : queueWait === "earlier"
                  ? t("queue.waitingEarlier")
                  : t("flow.progress")}
          </DialogDescription>
        </DialogHeader>
        <DialogBody className="flex flex-col gap-4">
          {steps.some((step) => step.earlier) && (
            <Button variant="outline" size="sm" disabled={loading} onClick={loadEarlier}>
              {loading ? t("session.loadingEarlier") : t("session.earlier")}
            </Button>
          )}
          {steps.map((step, i) => (
            <Field key={String(step.entry)}>
              <FieldLabel>
                {t("flow.step", { n: i + 1 })} · {t(step.label)}
              </FieldLabel>
              {step.prompt && (
                <p className="max-h-32 overflow-auto whitespace-pre-wrap break-words text-sm text-muted-foreground">
                  {step.prompt}
                </p>
              )}
              {step.result && (
                <p className="max-h-48 overflow-auto whitespace-pre-wrap break-words text-sm">
                  {step.result}
                </p>
              )}
              {step.error && <PrivateError>{step.error}</PrivateError>}
              {step.entry === checkpoint && step.prompt !== undefined && (
                <ContinueStep
                  prompt={step.prompt}
                  resume={(decision) => resume(step.entry, decision)}
                />
              )}
            </Field>
          ))}
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}

function ContinueStep({
  prompt,
  resume,
}: {
  prompt: string;
  resume: (decision?: StepDecision) => Promise<CommandOutcome>;
}) {
  const id = useId();
  const [draft, setDraft] = useState<StepDecision>();
  const invalid = decisionError(prompt, draft);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  async function run() {
    setPending(true);
    setError("");
    try {
      const outcome = await resume(draft);
      if (!outcome.accepted) setError(outcome.message || outcome.code);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  }
  return (
    <>
      <FieldLabel htmlFor={id}>{t("flow.answer")}</FieldLabel>
      <Textarea
        id={id}
        rows={2}
        maxLength={65536}
        disabled={pending}
        value={draft?.text ?? ""}
        onChange={(event) => {
          const text = event.target.value;
          setDraft(text ? { prompt, text } : undefined);
          setError("");
        }}
      />
      {(invalid || error) && <PrivateError>{invalid ? t(invalid) : error}</PrivateError>}
      <Button disabled={pending || !!invalid} onClick={run}>
        {t("flow.resume")}
      </Button>
    </>
  );
}
