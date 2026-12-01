import { Link01Icon, QrCodeScanIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Button } from "@/components/ui/button";
import { FieldError } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { Spinner } from "@/components/ui/spinner";
import { useMessages } from "../shared/useMessages.ts";
import type { PairInputControl } from "./usePairInput.ts";

// PairField takes anything to pair by, a link, a Node's code or an
// address, and says what trying it found; under it, where to get a link.
// Empty, where the page may look for Nodes on this computer once the
// person asks, its button looks. In the phone apps it also scans a code.
export function PairField({
  input,
  onScan,
  onFind,
  finding,
}: {
  input: PairInputControl;
  onScan?: (() => void) | undefined;
  onFind?: (() => void) | undefined;
  // finding says the page is looking, as the person asked.
  finding?: boolean | undefined;
}) {
  const t = useMessages();
  const { typed, state, setTyped, submit } = input;
  const trying = state.kind === "trying" || state.kind === "permission";
  const find = typed.trim() ? undefined : onFind;
  const busy = trying || (!typed.trim() && finding);
  return (
    <div className="grid w-full gap-2">
      <InputGroup size="lg">
        <InputGroupAddon>
          <HugeiconsIcon icon={Link01Icon} strokeWidth={2} />
        </InputGroupAddon>
        <InputGroupInput
          aria-label={t("pair.input")}
          placeholder={t("pair.inputPlaceholder")}
          value={typed}
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
          aria-invalid={state.kind === "bad" || state.kind === "noCode" || undefined}
          onChange={(e) => setTyped(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && typed.trim() && !trying) submit();
          }}
        />
        <InputGroupAddon align="inline-end">
          {onScan && (
            <InputGroupButton size="icon-sm" aria-label={t("pair.scan")} onClick={onScan}>
              <HugeiconsIcon icon={QrCodeScanIcon} strokeWidth={2} />
            </InputGroupButton>
          )}
          <InputGroupButton
            size="sm"
            variant="default"
            disabled={busy || (!find && !typed.trim())}
            onClick={find ?? submit}
          >
            {busy ? <Spinner /> : find ? t("pair.find") : t("pair.connect")}
          </InputGroupButton>
        </InputGroupAddon>
      </InputGroup>
      {state.kind === "bad" && <FieldError>{t("pair.bad")}</FieldError>}
      {state.kind === "noCode" && <FieldError>{t("pair.noReach")}</FieldError>}
      {state.kind === "noRelay" && <FieldError>{t("pair.noRelay")}</FieldError>}
      {state.kind === "none" && <FieldError>{t("address.none", { host: state.host })}</FieldError>}
      {state.kind === "inviteOnly" && (
        <p role="status" className="text-muted-foreground text-sm">
          {t("address.inviteOnly", { host: state.host })}
        </p>
      )}
      {state.kind === "permission" && (
        <p role="status" className="text-muted-foreground text-sm">
          {t("pair.permission")}
        </p>
      )}
      {state.kind === "blocked" && state.denied && (
        <p role="status" className="text-muted-foreground text-sm">
          {t("pair.localBlocked")}
        </p>
      )}
      {state.kind === "blocked" && (
        <Button className="w-full" render={<a href={state.page} />}>
          {t("address.open", { page: state.page.replace(/\/$/, "") })}
        </Button>
      )}
      <p className="text-muted-foreground text-sm">{t("pair.where")}</p>
    </div>
  );
}
