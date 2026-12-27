import { Uncertain } from "@openvandra/keywire/state";
import { ShareLevel } from "@vandra/app";
import {
  Button,
  CopyButton,
  Field,
  FieldError,
  FieldLabel,
  Input,
  Switch,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { sharedText, t } from "./messages.ts";
import { type ShareScope, shareDay, shareValidation } from "./shareValidation.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

export function ShareForm(props: {
  scope: ShareScope;
  now: () => number;
  pending?: boolean;
  unconfirmed?: boolean;
  creating?: boolean;
  recoveries?: WriteRecovery[];
  onSelectScope?: () => void;
  onCreate?: (choice: {
    level: ShareLevel;
    expiresMs: bigint;
    scope: ShareScope;
    review: boolean;
  }) => Promise<string>;
  /** Resolves with the link of the unconfirmed share, or undefined if there is none. */
  onCheck?: () => Promise<string | undefined>;
}) {
  const level = signal(ShareLevel.VIEW);
  const days = signal("7");
  const review = signal(true);
  const link = signal("");
  const linkScope = signal("");
  const error = signal("");
  const busy = signal(false);
  const earlier = signal(!!props.unconfirmed);
  const blocked = () => props.pending || busy() || props.unconfirmed;
  const reset = () => {
    link.set("");
    error.set("");
  };
  const failed = (e: unknown) =>
    error.set(
      sharedText("share.failed").replace("{error}", e instanceof Error ? e.message : String(e)),
    );
  const create = async () => {
    if (!props.onCreate || blocked()) return;
    const now = props.now();
    const count = Number(days());
    if (!Number.isInteger(count) || count < 0 || count > 36500) {
      error.set(sharedText("share.invalidExpiry"));
      return;
    }
    const expiresMs = count === 0 ? 0n : BigInt(now + count * shareDay);
    const invalid = shareValidation(level(), expiresMs, props.scope, now);
    if (invalid) {
      error.set(sharedText(invalid));
      return;
    }
    busy.set(true);
    error.set("");
    try {
      const scopeKey = JSON.stringify(props.scope);
      const made = await props.onCreate({
        level: level(),
        expiresMs,
        scope: props.scope,
        review: level() === ShareLevel.MESSAGE && review(),
      });
      linkScope.set(scopeKey);
      link.set(made);
      earlier.set(false);
    } catch (e) {
      if (e instanceof Uncertain || props.unconfirmed) {
        earlier.set(false);
      } else failed(e);
    } finally {
      busy.set(false);
    }
  };
  const showLink = (made: unknown) => {
    if (typeof made !== "string") return;
    error.set("");
    linkScope.set(JSON.stringify(props.scope));
    link.set(made);
  };
  const collect = async () => {
    if (!props.onCheck || props.pending || busy()) return;
    busy.set(true);
    error.set("");
    try {
      showLink(await props.onCheck());
    } catch (e) {
      failed(e);
    } finally {
      busy.set(false);
    }
  };
  return (
    <View class="gap-4">
      <Field>
        <FieldLabel text={sharedText("share.level")} />
        <WorkspaceChoice
          title={sharedText("share.level")}
          value={String(level())}
          disabled={blocked()}
          items={[
            { value: String(ShareLevel.VIEW), label: sharedText("guest.view") },
            { value: String(ShareLevel.MESSAGE), label: sharedText("guest.message") },
            { value: String(ShareLevel.APPROVE), label: sharedText("guest.approve") },
            { value: String(ShareLevel.MANAGE), label: sharedText("guest.manage") },
          ]}
          onValueChange={(value) => {
            level.set(Number(value) as ShareLevel);
            if (Number(value) >= ShareLevel.APPROVE && (days() === "0" || Number(days()) > 7))
              days.set("7");
            reset();
          }}
        />
      </Field>
      <If when={level() === ShareLevel.MESSAGE}>
        <Field orientation="horizontal">
          <FieldLabel text={sharedText("share.review")} />
          <Switch
            checked={review()}
            disabled={blocked()}
            onCheckedChange={(event) => {
              review.set(event.checked);
              reset();
            }}
          />
        </Field>
      </If>
      <If when={level() >= ShareLevel.APPROVE}>
        <FieldError>
          {sharedText(
            level() === ShareLevel.APPROVE ? "share.warningApprove" : "share.warningManage",
          )}
        </FieldError>
      </If>
      <Field>
        <FieldLabel text={sharedText("share.scope")} />
        <Button
          variant="outline"
          disabled={!props.onSelectScope || blocked()}
          onPress={() => {
            reset();
            props.onSelectScope?.();
          }}
        >
          {sharedText(
            props.scope.kind === "whole"
              ? "guest.whole"
              : props.scope.kind === "from"
                ? "guest.from"
                : props.scope.kind === "range"
                  ? "share.range"
                  : "share.pick",
          )}
        </Button>
      </Field>
      <Field>
        <FieldLabel text={sharedText("share.expires")} />
        <WorkspaceChoice
          title={sharedText("share.expires")}
          value={days()}
          disabled={blocked()}
          items={[
            { value: "1", label: sharedText("share.day") },
            { value: "7", label: sharedText("share.week") },
            ...(level() < ShareLevel.APPROVE
              ? [
                  { value: "30", label: sharedText("share.month") },
                  { value: "0", label: sharedText("share.never") },
                ]
              : []),
          ]}
          onValueChange={(value) => {
            days.set(value);
            reset();
          }}
        />
      </Field>
      <If when={error()}>
        <FieldError>{error()}</FieldError>
      </If>
      <WriteRecoveryPanel
        actions={props.recoveries ?? []}
        connected={!props.pending}
        onSuccess={(_, value) => showLink(value)}
        onAbandon={reset}
      />
      <If when={props.unconfirmed && !props.creating && !props.recoveries?.length}>
        <Text size="sm">The original share link is ready. Check again to retrieve it.</Text>
        <Button
          variant="outline"
          disabled={!props.onCheck || props.pending || busy()}
          onPress={() => void collect()}
        >
          {t("devices.checkAgain")}
        </Button>
      </If>
      <Button disabled={!props.onCreate || blocked()} onPress={() => void create()}>
        {sharedText(busy() || props.creating ? "share.creating" : "share.create")}
      </Button>
      <If when={link() && linkScope() === JSON.stringify(props.scope)}>
        <Field>
          <FieldLabel text={sharedText("share.link")} />
          <Input value={link()} readOnly />
          <CopyButton value={link()} />
          <If when={earlier()}>
            <Text size="sm" tone="muted">
              {t("share.earlier")}
            </Text>
          </If>
        </Field>
      </If>
    </View>
  );
}
