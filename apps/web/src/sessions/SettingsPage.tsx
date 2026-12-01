import { useSyncExternalStore } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { NodeClient } from "../node/nodes.ts";
import type { Scheme } from "../shared/colorScheme.ts";
import { enterSends } from "../shared/enterKey.ts";
import { isLanguagePreference, languageOptions, languagePreference } from "../shared/language.ts";
import { chosenMicrophone, keepMicrophoneOpen } from "../shared/microphone.ts";
import { colorScheme } from "../shared/theme.ts";
import { useMessages } from "../shared/useMessages.ts";
import {
  useChosenMicrophone,
  useMicrophoneOpen,
  useMicrophones,
} from "../shared/useMicrophones.ts";
import { AppUpdateSettings } from "./AppUpdateSettings.tsx";
import { ChildDefaultsSettings } from "./ChildDefaultsSettings.tsx";
import { networkChoices } from "./childDefaults.ts";
import type { NodeModel } from "./nodeModels.ts";
import { settingsSection } from "./settingsSections.ts";
import { useEnterSends } from "./useEnterSends.ts";
import { VoiceSettings } from "./VoiceSettings.tsx";

const schemes: Scheme[] = ["system", "light", "dark"];

// SettingsPage is what this client runs with: dictation, the app's own
// version and this device's preferences. Each machine's are on its page.
export function SettingsPage({
  nodes,
  models,
  entryKey,
}: {
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
  entryKey: string;
}) {
  // The Network's Nodes share the voice setting: set through this one.
  const t = useMessages();
  const entry = nodes.find((n) => n.entry.key === entryKey);
  const choices = networkChoices(models.values());
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("settings.title")}>
        {entry && <VoiceSettings client={entry.client} nodes={nodes} />}
        {entry && <ChildDefaultsSettings client={entry.client} {...choices} />}
        <AppUpdateSettings />
        <DevicePreferences />
      </AgentAppPage>
    </>
  );
}

// DevicePreferences are this device's own: its theme and, on a touch
// screen, what Enter does.
function DevicePreferences() {
  const t = useMessages();
  const scheme = useSyncExternalStore(colorScheme.subscribe, () => colorScheme.scheme);
  const sends = useEnterSends();
  return (
    <AgentAppProjectSection id={settingsSection.device} title={t("settings.device")}>
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel>{t("scheme.title")}</FieldLabel>
          <ToggleGroup
            size="sm"
            variant="outline"
            spacing={0}
            aria-label={t("scheme.title")}
            value={[scheme]}
            onValueChange={(v: string[]) => {
              if (v[0]) colorScheme.set(v[0] as Scheme);
            }}
          >
            {schemes.map((s) => (
              <ToggleGroupItem key={s} value={s}>
                {t(`scheme.option.${s}`)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </Field>
        <LanguageField />
        <MicrophoneField />
        <MicrophoneOpenField />
        <Field orientation="responsive" className="pointer-fine:hidden">
          <FieldLabel htmlFor="settings-enter">{t("enter.sends")}</FieldLabel>
          <div className="flex">
            <Switch
              id="settings-enter"
              checked={sends}
              onCheckedChange={(on) => enterSends.set(on)}
            />
          </div>
        </Field>
      </FieldGroup>
    </AgentAppProjectSection>
  );
}

function LanguageField() {
  const t = useMessages();
  const preference = useSyncExternalStore(languagePreference.subscribe, languagePreference.get);
  const items = [{ value: "system", label: t("language.system") }, ...languageOptions];
  return (
    <Field orientation="responsive">
      <FieldLabel htmlFor="settings-language">{t("language.title")}</FieldLabel>
      <Select
        items={items}
        value={preference}
        onValueChange={(value) => {
          if (isLanguagePreference(value)) languagePreference.set(value);
        }}
      >
        <SelectTrigger id="settings-language" className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map(({ value, label }) => (
            <SelectItem key={value} value={value}>
              {label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}

// The value of the system's default input, which a Select needs not empty.
const systemDefault = "default";

// MicrophoneField chooses the input dictation records from on this device.
function MicrophoneField() {
  const t = useMessages();
  const chosen = useChosenMicrophone();
  const { choices, refresh } = useMicrophones();
  const value = chosen || systemDefault;
  const items = choices.map((c) => ({ value: c.id || systemDefault, label: c.label }));
  return (
    <Field orientation="responsive">
      <FieldLabel>{t("microphone.title")}</FieldLabel>
      <Select
        items={items}
        value={value}
        onOpenChange={(open) => open && refresh()}
        onValueChange={(v) => {
          if (typeof v === "string") chosenMicrophone.set(v === systemDefault ? "" : v);
        }}
      >
        <SelectTrigger className="w-full" aria-label={t("microphone.title")}>
          <SelectValue>{items.find((i) => i.value === value)?.label}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {items.map((i) => (
            <SelectItem key={i.value} value={i.value}>
              {i.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}

// MicrophoneOpenField keeps the microphone open while Vandra is, so that
// dictation starts at once; the system shows it in use all along.
function MicrophoneOpenField() {
  const t = useMessages();
  const on = useMicrophoneOpen();
  return (
    <Field orientation="responsive">
      <FieldLabel htmlFor="settings-microphone-open">{t("microphone.keepOpen")}</FieldLabel>
      <div className="flex">
        <Switch
          id="settings-microphone-open"
          checked={on}
          onCheckedChange={(next) => keepMicrophoneOpen.set(next)}
        />
      </div>
    </Field>
  );
}
