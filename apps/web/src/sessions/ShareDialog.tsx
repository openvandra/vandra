import type { Remote } from "@bowl42/keywire/state";
import { create } from "@bufbuild/protobuf";
import {
  Alert02Icon,
  EyeIcon,
  Message01Icon,
  Settings01Icon,
  Share01Icon,
  Shield01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  encodeShareLink,
  generateInviteKey,
  getRelays,
  type Item,
  type Reach,
  revokeShare,
  type Share,
  ShareLevel,
  ShareLinkSchema,
  shareInvite,
} from "@vandra/app";
import { useMemo, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { QrCode } from "@/components/qr-code";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { SharePeople } from "./SharePeople.tsx";
import { SharingChoice } from "./SharingChoice.tsx";
import { sharePage } from "./shareAddress.ts";
import { levelLabel, shareLevels } from "./shareLabels.ts";
import { shareQrAvailable } from "./shareQr.ts";
import {
  inviteScope,
  type SelectionScope,
  ShareSelectionError,
  shareDay,
  shareValidation,
} from "./sharing.ts";

const levelIcons = {
  [ShareLevel.VIEW]: EyeIcon,
  [ShareLevel.MESSAGE]: Message01Icon,
  [ShareLevel.APPROVE]: Shield01Icon,
  [ShareLevel.MANAGE]: Settings01Icon,
};

export function ShareDialog({
  open,
  onOpenChange,
  client,
  session,
  title,
  reach,
  shares,
  items,
  scope: initialScope,
  onSelect,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  client: Remote;
  session: string;
  title: string;
  reach: Reach;
  shares: Share[];
  items: Item[];
  scope: SelectionScope;
  onSelect: (kind: "from" | "range" | "pick") => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg" closeLabel={t("sharing.close")}>
        <DialogHeader>
          <DialogTitle>{t("share.title", { title })}</DialogTitle>
        </DialogHeader>
        {open && (
          <DialogBody>
            <ShareForm
              key={JSON.stringify(initialScope)}
              client={client}
              session={session}
              title={title}
              reach={reach}
              shares={shares}
              items={items}
              initialScope={initialScope}
              onSelect={(kind) => {
                onOpenChange(false);
                onSelect(kind);
              }}
            />
          </DialogBody>
        )}
      </DialogContent>
    </Dialog>
  );
}
function ShareForm({
  client,
  session,
  title,
  reach,
  shares,
  items,
  initialScope,
  onSelect,
}: {
  client: Remote;
  session: string;
  title: string;
  reach: Reach;
  shares: Share[];
  items: Item[];
  initialScope: SelectionScope;
  onSelect: (kind: "from" | "range" | "pick") => void;
}) {
  const [level, setLevel] = useState(ShareLevel.VIEW);
  const [days, setDays] = useState("7");
  const [scope, setScope] = useState(initialScope);
  const [review, setReview] = useState(true);
  const [link, setLink] = useState("");
  const qr = useMemo(() => shareQrAvailable(link), [link]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const elevated = level >= ShareLevel.APPROVE;
  const chooseLevel = (next: ShareLevel) => {
    setLevel(next);
    setLink("");
    if (next !== ShareLevel.VIEW) setScope({ kind: "whole" });
    if (next >= ShareLevel.APPROVE && (days === "0" || Number(days) > 7)) setDays("7");
  };
  const make = async () => {
    if (busy) return;
    const now = Date.now();
    const expiresMs = days === "0" ? 0n : BigInt(now + Number(days) * shareDay);
    const invalid = shareValidation(level, expiresMs, scope, now);
    if (invalid) {
      setError(t(invalid));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const selected = inviteScope(scope, items);
      const relays = await getRelays(client);
      const key = generateInviteKey();
      const invite = await shareInvite(client, {
        session,
        title,
        level,
        inviteKey: key.publicKey,
        expiresMs,
        scope: selected,
        review: level === ShareLevel.MESSAGE && review,
      });
      setLink(
        `${sharePage(location.origin, relays.states)}#/share/${encodeShareLink(
          create(ShareLinkSchema, {
            invite,
            inviteSeed: key.seed,
            reach: { ...reach, relays: relays.urls },
          }),
        )}`,
      );
    } catch (e) {
      setError(
        e instanceof ShareSelectionError
          ? t("share.invalidSelection")
          : t("share.failed", { error: e instanceof Error ? e.message : String(e) }),
      );
    } finally {
      setBusy(false);
    }
  };
  const scopes = [
    { value: "whole", label: t("guest.whole") },
    { value: "from", label: t("guest.from") },
    { value: "range", label: t("share.range") },
    { value: "pick", label: t("share.pick") },
  ];
  return (
    <div className="grid gap-6">
      <Field>
        <FieldLabel>{t("share.level")}</FieldLabel>
        <ToggleGroup
          variant="outline"
          spacing={0}
          className="w-full"
          disabled={busy}
          value={[String(level)]}
          onValueChange={(value: string[]) => {
            const next = shareLevels.find((l) => String(l) === value[0]);
            if (next !== undefined) chooseLevel(next);
          }}
        >
          {shareLevels.map((l) => (
            <ToggleGroupItem key={l} value={String(l)} className="flex-1">
              {/* On a phone the four with their icons ran past its edge,
                  and the form with them. */}
              <HugeiconsIcon icon={levelIcons[l]} strokeWidth={2} className="max-sm:hidden" />
              {levelLabel(l)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </Field>
      {level === ShareLevel.MESSAGE && (
        <Field orientation="horizontal">
          <FieldLabel htmlFor="share-review">{t("share.review")}</FieldLabel>
          <Switch
            disabled={busy}
            id="share-review"
            checked={review}
            onCheckedChange={(v) => {
              setReview(v);
              setLink("");
            }}
          />
        </Field>
      )}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field>
          <FieldLabel>{t("share.scope")}</FieldLabel>
          <SharingChoice
            disabled={busy}
            label={t("share.scope")}
            value={scope.kind}
            choices={level === ShareLevel.VIEW ? scopes : scopes.slice(0, 1)}
            onChange={(kind) => {
              setLink("");
              if (kind === "whole") setScope({ kind: "whole" });
              else if (kind === initialScope.kind) setScope(initialScope);
              else if (kind === "from" || kind === "range" || kind === "pick") onSelect(kind);
            }}
          />
        </Field>
        <Field>
          <FieldLabel>{t("share.expires")}</FieldLabel>
          <SharingChoice
            disabled={busy}
            label={t("share.expires")}
            value={days}
            choices={[
              { value: "1", label: t("share.day") },
              { value: "7", label: t("share.week") },
              ...(elevated
                ? []
                : [
                    { value: "30", label: t("share.month") },
                    { value: "0", label: t("share.never") },
                  ]),
            ]}
            onChange={(v) => {
              setDays(v);
              setLink("");
            }}
          />
        </Field>
      </div>
      {elevated && (
        <Alert>
          <HugeiconsIcon icon={Alert02Icon} strokeWidth={2} />
          <AlertDescription>
            {t(level === ShareLevel.APPROVE ? "share.warningApprove" : "share.warningManage")}
          </AlertDescription>
        </Alert>
      )}
      {error && <FieldError>{error}</FieldError>}
      {link ? (
        <div className="flex flex-col items-center gap-4 sm:flex-row">
          {qr ? (
            <QrCode value={link} label={t("share.qr")} />
          ) : (
            <span className="text-xs text-muted-foreground">{t("share.qrUnavailable")}</span>
          )}
          <div className="grid w-full min-w-0 flex-1 gap-2">
            <div className="flex items-center gap-2">
              <Input value={link} readOnly aria-label={t("share.link")} className="min-w-0" />
              <CopyButton
                value={link}
                labels={{
                  copy: t("share.copy"),
                  copied: t("share.copied"),
                  failed: t("copy.failed"),
                }}
              />
            </div>
            <p className="text-xs text-muted-foreground">{t("share.oneUse")}</p>
          </div>
        </div>
      ) : (
        <Button disabled={busy} onClick={() => void make()}>
          <HugeiconsIcon icon={Share01Icon} strokeWidth={2} />
          {t(busy ? "share.creating" : "share.create")}
        </Button>
      )}
      <AgentAppProjectSection title={t("share.people")}>
        <SharePeople shares={shares} onRevoke={(s) => revokeShare(client, s.id)} />
      </AgentAppProjectSection>
    </div>
  );
}
