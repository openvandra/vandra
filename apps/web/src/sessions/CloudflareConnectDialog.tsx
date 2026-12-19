import { LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type CloudflareConnect, CloudflareStage, type Relays } from "@vandra/app";
import { type FormEvent, type ReactNode, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  InputGroupText,
} from "@/components/ui/input-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { cn } from "@/lib/utils";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import {
  type CloudflarePlace,
  type ConnectStep,
  connectStep,
  deploySteps,
  placeIn,
  WORKERS_DEV,
} from "./cloudflare.ts";
import { SetupStep, SetupSteps } from "./SetupSteps.tsx";

const CLOUDFLARE_DASHBOARD = "https://dash.cloudflare.com/";

type Connect = (
  token: string,
  account?: string,
  place?: CloudflarePlace,
) => Promise<CloudflareConnect | undefined>;

// ON_WORKERS_DEV is the choice of workers.dev among the account's zones,
// whose ids are hex.
const ON_WORKERS_DEV = "workers.dev";

// CloudflareConnectDialog takes a Cloudflare token for this Node to deploy
// the relay Worker with, and follows the deploy.
export function CloudflareConnectDialog({
  open,
  relays,
  error,
  connect,
  onClose,
}: {
  open: boolean;
  relays: Relays | undefined;
  error: string;
  connect: Connect;
  onClose: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent closeLabel={t("markdown.close")}>
        {/* Mounted per opening, so that the token never outlives it. */}
        {open && <ConnectForm relays={relays} error={error} connect={connect} />}
      </DialogContent>
    </Dialog>
  );
}

function ConnectForm({
  relays,
  error,
  connect,
}: {
  relays: Relays | undefined;
  error: string;
  connect: Connect;
}) {
  const [token, setToken] = useState("");
  const [account, setAccount] = useState("");
  const [zone, setZone] = useState<string>();
  // A name of its own, unlikely to be one of the domain's already.
  const [name, setName] = useState("vandra-relay");
  const [answer, setAnswer] = useState<CloudflareConnect>();
  const [sending, setSending] = useState(false);
  const step = connectStep(answer, relays);
  const tokenFailed =
    step.kind === "failed" &&
    (step.problem === "cloudflare.problem.token" ||
      step.problem === "cloudflare.problem.permission" ||
      step.problem === "cloudflare.problem.noAccount");
  const tokenURL = relays?.cloudflare?.tokenUrl;
  const clean = token.trim();
  // A domain of the account's by default: workers.dev is blocked on some
  // networks.
  const chosen = step.kind === "place" ? (zone ?? step.zones[0]?.id ?? ON_WORKERS_DEV) : "";
  const inZone = step.kind === "place" ? step.zones.find((z) => z.id === chosen) : undefined;
  const place = inZone ? placeIn(name, inZone) : WORKERS_DEV;
  const ready =
    !!clean && (step.kind !== "account" || !!account) && (step.kind !== "place" || !!place);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (sending || !ready) return;
    setSending(true);
    const out = await connect(clean, ...choice(step, account, place));
    setSending(false);
    if (out) setAnswer(out);
  };
  const asking =
    step.kind === "token" ||
    step.kind === "account" ||
    step.kind === "place" ||
    step.kind === "failed";
  return (
    <form onSubmit={(event) => void submit(event)} className="grid gap-4" noValidate>
      <DialogHeader>
        <DialogTitle>{t("cloudflare.connect")}</DialogTitle>
      </DialogHeader>
      {step.kind === "deploying" && <DeployProgress relays={relays} />}
      {step.kind === "done" && (
        <div className="grid gap-2" role="status">
          <div className="flex items-center gap-2 text-sm">
            <StatusMark tone="success" label={t("cloudflare.done")} />
            {t("cloudflare.doneNote")}
          </div>
          {step.note && <FieldDescription>{t(step.note)}</FieldDescription>}
        </div>
      )}
      {asking && step.kind === "account" && (
        <Field>
          <FieldLabel>{t("cloudflare.step.pick")}</FieldLabel>
          <Select
            items={step.accounts.map((a) => ({ value: a.id, label: a.name || a.id }))}
            value={account || null}
            onValueChange={(id) => setAccount(id ?? "")}
          >
            <SelectTrigger aria-label={t("cloudflare.account")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {step.accounts.map((a) => (
                <SelectItem key={a.id} value={a.id}>
                  {a.name || a.id}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      )}
      {step.kind === "place" && (
        <>
          <FieldDescription>{t("cloudflare.step.place")}</FieldDescription>
          <Field>
            <FieldLabel>{t("cloudflare.place.address")}</FieldLabel>
            <Select
              items={[
                ...step.zones.map((z) => ({ value: z.id, label: z.name })),
                { value: ON_WORKERS_DEV, label: t("cloudflare.place.workersDev") },
              ]}
              value={chosen}
              onValueChange={(id) => setZone(id ?? ON_WORKERS_DEV)}
            >
              <SelectTrigger aria-label={t("cloudflare.place.address")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {step.zones.map((z) => (
                  <SelectItem key={z.id} value={z.id}>
                    {z.name}
                  </SelectItem>
                ))}
                <SelectItem value={ON_WORKERS_DEV}>{t("cloudflare.place.workersDev")}</SelectItem>
              </SelectContent>
            </Select>
            {step.zonesDenied && (
              <FieldDescription>{t("cloudflare.place.zonesDenied")}</FieldDescription>
            )}
          </Field>
          {inZone && (
            <Field data-invalid={!place || undefined}>
              <FieldLabel htmlFor="cloudflare-name">{t("cloudflare.place.name")}</FieldLabel>
              <InputGroup>
                <InputGroupInput
                  id="cloudflare-name"
                  value={name}
                  autoComplete="off"
                  spellCheck={false}
                  aria-invalid={!place || undefined}
                  onChange={(event) => setName(event.target.value)}
                />
                <InputGroupAddon align="inline-end">
                  <InputGroupText>.{inZone.name}</InputGroupText>
                </InputGroupAddon>
              </InputGroup>
            </Field>
          )}
        </>
      )}
      {(step.kind === "token" || step.kind === "failed") && (
        <SetupSteps>
          <SetupStep n={1} title={t("cloudflare.step.account")}>
            <OutLink href={CLOUDFLARE_DASHBOARD}>{t("cloudflare.openCloudflare")}</OutLink>
          </SetupStep>
          <SetupStep n={2} title={t("cloudflare.step.token")}>
            {tokenURL && <OutLink href={tokenURL}>{t("cloudflare.createToken")}</OutLink>}
          </SetupStep>
          <SetupStep
            n={3}
            title={<label htmlFor="cloudflare-token">{t("cloudflare.step.paste")}</label>}
          >
            <Field data-invalid={tokenFailed || undefined}>
              <Input
                id="cloudflare-token"
                type="password"
                className="font-mono"
                placeholder={t("cloudflare.token")}
                value={token}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={tokenFailed || undefined}
                onChange={(event) => setToken(event.target.value)}
              />
            </Field>
          </SetupStep>
        </SetupSteps>
      )}
      {step.kind === "failed" && (
        <FieldError className="wrap-anywhere">
          {t(step.problem)} {relays?.cloudflare?.healthDetail}
        </FieldError>
      )}
      {asking && error && <FieldError>{error}</FieldError>}
      <DialogFooter>
        <DialogClose render={<Button variant="outline" />}>
          {asking ? t("dialog.cancel") : t("cloudflare.close")}
        </DialogClose>
        {asking && (
          <Button type="submit" disabled={sending || !ready}>
            {sending && <Spinner data-icon="inline-start" />}
            {t("cloudflare.connectAction")}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}

// DeployProgress lists a deploy's stages: those done, the one under way
// and those to come; at a new host, why the last may take a while.
function DeployProgress({ relays }: { relays: Relays | undefined }) {
  const cf = relays?.cloudflare;
  const steps = deploySteps(cf?.stage ?? CloudflareStage.UNSPECIFIED);
  const answering = cf?.stage === CloudflareStage.ANSWERING;
  return (
    <div className="grid gap-3" role="status">
      <ol className="grid gap-2">
        {steps.map((step) => (
          <li
            key={step.key}
            className={cn(
              "flex items-center gap-2 text-sm",
              step.at === "next" && "text-muted-foreground",
            )}
          >
            <StatusMark
              tone={step.at === "done" ? "success" : "neutral"}
              busy={step.at === "now"}
              grey={step.at === "next"}
              label={t(`cloudflare.stage.${step.at}`)}
            />
            {t(step.key)}
          </li>
        ))}
      </ol>
      {answering && cf?.host && (
        <FieldDescription>{t("cloudflare.stage.certificate", { host: cf.host })}</FieldDescription>
      )}
      <FieldDescription>{t("cloudflare.background")}</FieldDescription>
    </div>
  );
}

// choice is what a connect sends at step: the account chosen, then where
// the Worker answers.
function choice(
  step: ConnectStep,
  account: string,
  place: CloudflarePlace | undefined,
): [string | undefined, CloudflarePlace | undefined] {
  if (step.kind === "account") return [account, undefined];
  if (step.kind === "place") return [step.account, place];
  return [undefined, undefined];
}

function OutLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <Button
      variant="outline"
      size="sm"
      className="justify-self-start"
      render={<a href={href} target="_blank" rel="noopener noreferrer" />}
    >
      {children}
      <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} data-icon="inline-end" />
    </Button>
  );
}
