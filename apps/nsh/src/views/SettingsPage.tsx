import {
  AgentAppPage,
  Field,
  FieldGroup,
  FieldLabel,
  IconButton,
  Select,
  Switch,
  Text,
  ToggleGroup,
  ToggleGroupItem,
} from "agentui/native";
import { platform } from "nsh";
import { type LanguagePreference, languageOptions } from "../language.ts";
import { sharedText, t } from "./messages.ts";

export type ThemePreference = "system" | "light" | "dark";
export type PictureQuality = "auto" | "save-data" | "sharp";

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
  /** Why the system shows none of the app's notifications, where it does not. */
  noticesTrouble?: "off" | "unavailable";
}) {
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
        <If
          when={
            platform.idiom === "phone" && props.enterSends !== undefined && props.onEnterSendsChange
          }
        >
          <Field orientation="responsive">
            <FieldLabel text={t("enter.sends")} />
            <Switch
              accessibilityLabel={t("enter.sends")}
              checked={props.enterSends}
              onCheckedChange={(e) => props.onEnterSendsChange?.(e.checked)}
            />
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
