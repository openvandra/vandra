import { ArrowLeft01Icon, ArrowRight01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { Spinner } from "@/components/ui/spinner";
import type { NearbyNode } from "../node/nearby.ts";
import type { OIDCTarget } from "../node/oidc.ts";
import type { Phase } from "../node/setup.ts";
import styles from "../shared/Doodle.module.css";
import { brandPalette } from "../shared/Doodle.tsx";
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useOwnIcon } from "../shared/useOwnIcon.ts";
import { Critter } from "./Critter.tsx";
import { Manuals } from "./Manuals.tsx";
import { OIDCPairing } from "./OIDCPairing.tsx";

// Knock asks node to let this browser in, with its password if given.
export type Knock = (node: NearbyNode, password?: string) => Promise<Phase>;

// PasswordEntry lets this browser into a Node that takes a password: the
// Node's critter waits for it, and shakes its head at a wrong one.
export function PasswordEntry({
  node,
  onKnock,
  onBack,
  oidc,
}: {
  node: NearbyNode;
  oidc?: OIDCTarget | undefined;
  onKnock: Knock;
  onBack?: (() => void) | undefined;
}) {
  const icon = useOwnIcon();
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [wrong, setWrong] = useState(false);
  // Each wrong one shakes the field again.
  const [tries, setTries] = useState(0);
  const [error, setError] = useState("");
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!password || busy) return;
    setBusy(true);
    setError("");
    const phase = await onKnock(node, password);
    setBusy(false);
    if (phase.kind !== "unpaired") return;
    if (phase.wrongPassword) {
      setWrong(true);
      setTries((n) => n + 1);
    } else setError(t("pair.failed", { error: phase.error ?? "" }));
  };
  return (
    <main
      className={`${brandPalette} ${styles.scene} relative flex min-h-dvh flex-col items-center justify-center bg-background px-4 py-8`}
    >
      {onBack && (
        <Button
          variant="ghost"
          size="icon"
          className="absolute top-4 start-4"
          aria-label={t("password.back")}
          onClick={onBack}
        >
          <HugeiconsIcon icon={ArrowLeft01Icon} strokeWidth={2} className="rtl:rotate-180" />
        </Button>
      )}
      <form
        className={`${styles.enter} flex w-full max-w-xs flex-col items-center gap-6`}
        onSubmit={(e) => void submit(e)}
      >
        <Critter id="here" mood={wrong ? "sad" : "looking"} size={104} icon={icon} />
        <h1 className="font-heading font-medium text-lg">
          <Masked value={node.name} />
        </h1>
        <Field
          key={tries}
          data-invalid={wrong || !!error || undefined}
          {...(tries ? { className: styles.nudge } : {})}
        >
          <InputGroup size="lg">
            <InputGroupInput
              type="password"
              name="password"
              autoComplete="current-password"
              aria-label={t("password.label")}
              placeholder={t("password.label")}
              autoFocus={focusOnOpen()}
              value={password}
              aria-invalid={wrong || undefined}
              onChange={(e) => {
                setPassword(e.target.value);
                setWrong(false);
              }}
            />
            <InputGroupAddon align="inline-end">
              <InputGroupButton
                type="submit"
                size="icon-sm"
                variant="default"
                aria-label={t("password.open")}
                disabled={!password || busy}
              >
                {busy ? <Spinner /> : <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />}
              </InputGroupButton>
            </InputGroupAddon>
          </InputGroup>
          {wrong && <PrivateError>{t("password.wrong")}</PrivateError>}
          {error && <PrivateError>{error}</PrivateError>}
        </Field>
        <OIDCPairing target={oidc} />
      </form>
      <div className="mt-6">
        <Manuals />
      </div>
    </main>
  );
}
