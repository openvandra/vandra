import {
  AgentAppPage,
  Button,
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  IconButton,
  Select,
  Text,
  ToggleGroup,
  ToggleGroupItem,
} from "agentui/native";
import { platform } from "nsh";
import { type LanguagePreference, languageOptions } from "../language.ts";
import type { DefaultPermissionPreference } from "../shared/defaultPermission.ts";
import { sharedText, t } from "./messages.ts";

export type ThemePreference = "system" | "light" | "dark";
export type PictureQuality = "auto" | "save-data" | "sharp";
export type FollowUpPreference = "queue" | "steer";

export function SettingsPage(props: {
  /** Opens the settings' list, from the title's row, where no header has it. */
  onList?: () => void;
  language: LanguagePreference;
  onLanguageChange: (value: LanguagePreference) => void;
  theme: ThemePreference;
  onThemeChange: (value: ThemePreference) => void;
  pictureQuality?: PictureQuality;
  onPictureQualityChange?: (value: PictureQuality) => void;
  enterSends?: boolean;
  onEnterSendsChange?: (value: boolean) => void;
  followUp?: FollowUpPreference;
  onFollowUpChange?: (value: FollowUpPreference) => void;
  defaultPermission?: DefaultPermissionPreference;
  onDefaultPermissionChange?: (value: DefaultPermissionPreference) => void;
  preferencesError?: string;
  onReloadPreferences?: () => void;
  /** Why the system shows none of the app's notifications, where it does not. */
  noticesTrouble?: "off" | "unavailable";
}) {
  const modEnterLabel = platform.os === "macos" || platform.os === "ios" ? "⌘+Enter" : "Ctrl+Enter";
  return (
    <AgentAppPage
      title={t("settings.general")}
      actions={
        <If when={props.onList}>
          <IconButton
            icon="SidebarLeft"
            label={sharedText("app.toggleSidebar")}
            onPress={() => props.onList!()}
          />
        </If>
      }
    >
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel text={t("scheme.title")} />
          <ToggleGroup
            value={[props.theme!]}
            onValueChange={({ value }) => {
              if (value[0]) props.onThemeChange?.(value[0] as ThemePreference);
            }}
            accessibilityLabel={t("scheme.title")}
            variant="outline"
            size="sm"
          >
            <ToggleGroupItem value="system">{t("scheme.system")}</ToggleGroupItem>
            <ToggleGroupItem value="light">{t("scheme.light")}</ToggleGroupItem>
            <ToggleGroupItem testID="settings-dark" value="dark">
              {t("scheme.dark")}
            </ToggleGroupItem>
          </ToggleGroup>
        </Field>
        <Field orientation="responsive">
          <FieldLabel text={sharedText("language.title")} />
          <Select
            class="w-full"
            accessibilityLabel={sharedText("language.title")}
            value={props.language}
            items={[
              { value: "system", title: sharedText("language.system") },
              ...languageOptions.map(({ value, label }) => ({ value, title: label })),
            ]}
            onChange={(event) => props.onLanguageChange(event.value as LanguagePreference)}
          />
        </Field>
        <If when={props.pictureQuality !== undefined && props.onPictureQualityChange}>
          <Field orientation="responsive">
            <FieldLabel text={t("quality.title")} />
            <ToggleGroup
              value={[props.pictureQuality!]}
              onValueChange={({ value }) => {
                if (value[0]) props.onPictureQualityChange?.(value[0] as PictureQuality);
              }}
              accessibilityLabel={t("quality.title")}
              variant="outline"
              size="sm"
            >
              <ToggleGroupItem value="auto">{t("quality.auto")}</ToggleGroupItem>
              <ToggleGroupItem value="save-data">{t("quality.saveData")}</ToggleGroupItem>
              <ToggleGroupItem value="sharp">{t("quality.sharp")}</ToggleGroupItem>
            </ToggleGroup>
          </Field>
        </If>
        <If when={props.enterSends !== undefined && props.onEnterSendsChange}>
          <Field orientation="responsive">
            <FieldLabel text={t("send.title")} />
            <ToggleGroup
              value={[props.enterSends ? "enter" : "mod-enter"]}
              onValueChange={({ value }) => {
                if (value[0]) props.onEnterSendsChange?.(value[0] === "enter");
              }}
              accessibilityLabel={t("send.title")}
              variant="outline"
              size="sm"
            >
              <ToggleGroupItem testID="settings-send-enter" value="enter">
                Enter
              </ToggleGroupItem>
              <ToggleGroupItem testID="settings-send-mod-enter" value="mod-enter">
                {modEnterLabel}
              </ToggleGroupItem>
            </ToggleGroup>
          </Field>
        </If>
        <If when={props.followUp !== undefined && props.onFollowUpChange}>
          <Field orientation="responsive">
            <FieldLabel text={t("followUp.title")} />
            <ToggleGroup
              value={[props.followUp!]}
              onValueChange={({ value }) => {
                if (value[0]) props.onFollowUpChange?.(value[0] as FollowUpPreference);
              }}
              accessibilityLabel={t("followUp.title")}
              variant="outline"
              size="sm"
            >
              <ToggleGroupItem testID="settings-followup-queue" value="queue">
                {t("followUp.queue")}
              </ToggleGroupItem>
              <ToggleGroupItem testID="settings-followup-steer" value="steer">
                {t("followUp.steer")}
              </ToggleGroupItem>
            </ToggleGroup>
          </Field>
        </If>
        <If when={props.defaultPermission !== undefined && props.onDefaultPermissionChange}>
          <Field orientation="responsive">
            <FieldLabel text={t("defaultPermission.title")} />
            <Select
              testID="settings-default-permission"
              class="w-full"
              accessibilityLabel={t("defaultPermission.title")}
              value={props.defaultPermission!}
              items={[
                { value: "last-used", title: t("defaultPermission.lastUsed") },
                { value: "read-only", title: t("defaultPermission.readOnly") },
                { value: "ask", title: t("defaultPermission.ask") },
                { value: "auto-edit", title: t("defaultPermission.autoEdit") },
                { value: "full", title: t("defaultPermission.full") },
                { value: "dangerous", title: t("defaultPermission.dangerous") },
              ]}
              onChange={(event) =>
                props.onDefaultPermissionChange?.(event.value as DefaultPermissionPreference)
              }
            />
            <FieldDescription>{t("defaultPermission.description")}</FieldDescription>
            <If when={props.preferencesError}>
              <Text testID="preferences-load-error" size="sm" tone="muted">
                {props.preferencesError}
              </Text>
              <If when={props.onReloadPreferences}>
                <Button variant="outline" onPress={() => props.onReloadPreferences!()}>
                  {t("dialog.retry")}
                </Button>
              </If>
            </If>
          </Field>
        </If>
        <If when={props.noticesTrouble}>
          <Text testID="notices-trouble" size="sm" tone="muted">
            {t(props.noticesTrouble === "off" ? "notices.off" : "notices.unavailable")}
          </Text>
        </If>
      </FieldGroup>
    </AgentAppPage>
  );
}
