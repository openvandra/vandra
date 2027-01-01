import { use, useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { AgentAppHeader, useAgentAppLayout } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Field, FieldDescription, FieldGroup, FieldLabel, FieldTitle } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { NodeClient } from "../node/nodes.ts";
import type { Scheme } from "../shared/colorScheme.ts";
import { DiagnosticsButton } from "../shared/DiagnosticsButton.tsx";
import { enterSends } from "../shared/enterKey.ts";
import { isLanguagePreference, languageOptions, languagePreference } from "../shared/language.ts";
import {
  type LocalPathAction,
  localPathActions,
  localPathClick,
} from "../shared/localPathClick.ts";
import { useMasking } from "../shared/Masked.tsx";
import { masking } from "../shared/masking.ts";
import { chosenMicrophone, keepMicrophoneOpen } from "../shared/microphone.ts";
import { PairAgain, PairAgainContext } from "../shared/PairAgain.tsx";
import { pictureQuality, type Quality, qualities } from "../shared/pictureQuality.ts";
import { desktopWindow } from "../shared/shell.ts";
import { colorScheme } from "../shared/theme.ts";
import { useMessages } from "../shared/useMessages.ts";
import {
  useChosenMicrophone,
  useMicrophoneOpen,
  useMicrophones,
} from "../shared/useMicrophones.ts";
import { AccessTokens } from "./AccessTokens.tsx";
import { AntigravitySettings } from "./AntigravitySettings.tsx";
import { ChildDefaultsSettings } from "./ChildDefaultsSettings.tsx";
import { networkChoices } from "./childDefaults.ts";
import { DefaultPermissionsSettings } from "./DefaultPermissionsSettings.tsx";
import { ExitSettings } from "./ExitSettings.tsx";
import { Manuals } from "./Manuals.tsx";
import { type NodeModel, networkAntigravity } from "./nodeModels.ts";
import { entryNode } from "./nodePreference.ts";
import { RouterSettings } from "./RouterSettings.tsx";
import { type SettingsSubpage, settingsLabels } from "./settingsPages.ts";
import { TerminalFontFields } from "./TerminalFontFields.tsx";
import { UpdatesSettings } from "./UpdatesSettings.tsx";
import { useEnterSends } from "./useEnterSends.ts";
import { VoiceSettings } from "./VoiceSettings.tsx";

const schemes: Scheme[] = ["system", "light", "dark"];

export function SettingsPage({
  nodes,
  models,
  entryKey,
  page,
}: {
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
  entryKey: string;
  page: SettingsSubpage | undefined;
}) {
  const t = useMessages();
  const current = page ?? "general";
  const entry = entryNode(nodes, entryKey);
  const entryModel = entry ? models.get(entry.entry.key) : undefined;
  const { phone, shellBar } = useAgentAppLayout();
  const scroll = useRef<HTMLDivElement>(null);
  // biome-ignore lint/correctness/useExhaustiveDependencies: Each category starts at the top of the shared scroller.
  useLayoutEffect(() => {
    if (scroll.current) scroll.current.scrollTop = 0;
  }, [current]);

  return (
    <>
      <AgentAppHeader labels={{ toggleSidebar: t("app.toggleSidebar") }} />
      <AgentAppPage
        ref={scroll}
        title={t(settingsLabels[current])}
        actions={
          phone && shellBar ? (
            <SidebarTrigger label={t("app.toggleSidebar")} size="icon-lg" aria-haspopup="dialog" />
          ) : undefined
        }
      >
        {current === "general" && (
          <>
            <DevicePreferences />
            <AgentAppProjectSection title={t("diagnostics.section")}>
              <DiagnosticsButton />
            </AgentAppProjectSection>
          </>
        )}
        {current === "exits" && entry && entryModel && (
          <ExitSettings
            client={entry.client}
            model={entryModel}
            offNodes={nodes
              .filter((n) => models.get(n.entry.key)?.exitParticipation?.off)
              .map((n) => n.entry.name)}
          />
        )}
        {current === "voice" && (
          <AgentAppProjectSection title={t("settings.device")}>
            <FieldGroup>
              <MicrophoneField />
              <MicrophoneOpenField />
            </FieldGroup>
          </AgentAppProjectSection>
        )}
        {/* Keep form drafts and pending save feedback when switching categories. */}
        {entry && (
          <div hidden={current !== "speech-recognition"}>
            <VoiceSettings client={entry.client} nodes={nodes} />
          </div>
        )}
        {entry && (
          <div hidden={current !== "agent-sessions"}>
            <FieldGroup>
              <AntigravitySettings
                client={entry.client}
                held={networkAntigravity(models.values())}
              />
              <DefaultPermissionsSettings agents={networkChoices(models.values()).agents} />
              <ChildDefaultsSettings client={entry.client} {...networkChoices(models.values())} />
            </FieldGroup>
          </div>
        )}
        {entry && (
          <div hidden={current !== "routing"}>
            <RouterSettings
              key={entry.entry.key}
              client={entry.client}
              node={entry.entry.node}
              peers={nodes.flatMap((n) => (n.entry.node ? [n.entry.node] : []))}
            />
          </div>
        )}
        {current === "access-tokens" && <AccessTokens nodes={nodes} />}
        {current === "updates" && <UpdatesSettings nodes={nodes} entryKey={entryKey} />}
      </AgentAppPage>
    </>
  );
}

function DevicePreferences() {
  const t = useMessages();
  const scheme = useSyncExternalStore(colorScheme.subscribe, () => colorScheme.scheme);
  const sends = useEnterSends();
  const pairs = use(PairAgainContext) !== undefined;
  const masked = useMasking();
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldTitle id="settings-theme">{t("scheme.title")}</FieldTitle>
        <ToggleGroup
          size="sm"
          variant="outline"
          spacing={0}
          aria-labelledby="settings-theme"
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
      <Field orientation="responsive">
        <FieldLabel htmlFor="settings-mask">{t("mask.title")}</FieldLabel>
        <div className="flex">
          <Switch
            id="settings-mask"
            checked={masked}
            onCheckedChange={masking.set}
            aria-describedby="mask-description"
          />
        </div>
        <FieldDescription id="mask-description">{t("mask.description")}</FieldDescription>
      </Field>
      <QualityField />
      {desktopWindow() && <LocalPathClickField />}
      <TerminalFontFields />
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
      {pairs && (
        <Field orientation="responsive">
          <FieldTitle>{t("pair.title")}</FieldTitle>
          <PairAgain />
        </Field>
      )}
      <Field orientation="responsive">
        <FieldTitle>{t("manual.help")}</FieldTitle>
        <Manuals />
      </Field>
    </FieldGroup>
  );
}

function LanguageField() {
  const t = useMessages();
  const preference = useSyncExternalStore(languagePreference.subscribe, languagePreference.get);
  const items = [{ value: "system", label: t("language.system") }, ...languageOptions];
  return (
    <Field orientation="responsive">
      <FieldLabel id="settings-language-label" htmlFor="settings-language">
        {t("language.title")}
      </FieldLabel>
      <Select
        items={items}
        value={preference}
        onValueChange={(value) => {
          if (isLanguagePreference(value)) languagePreference.set(value);
        }}
      >
        <SelectTrigger
          id="settings-language"
          aria-labelledby="settings-language-label"
          className="w-full"
        >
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
      <FieldLabel id="settings-microphone-label" htmlFor="settings-microphone">
        {t("microphone.title")}
      </FieldLabel>
      <Select
        items={items}
        value={value}
        onOpenChange={(open) => open && refresh()}
        onValueChange={(v) => {
          if (typeof v === "string") chosenMicrophone.set(v === systemDefault ? "" : v);
        }}
      >
        <SelectTrigger
          id="settings-microphone"
          aria-labelledby="settings-microphone-label"
          className="w-full"
        >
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

// QualityField is the picture this device asks of remote pages.
function QualityField() {
  const t = useMessages();
  const quality = useSyncExternalStore(pictureQuality.subscribe, () => pictureQuality.quality);
  return (
    <Field orientation="responsive">
      <FieldTitle id="settings-quality">{t("quality.title")}</FieldTitle>
      <ToggleGroup
        size="sm"
        variant="outline"
        spacing={0}
        aria-labelledby="settings-quality"
        value={[quality]}
        onValueChange={(v: string[]) => {
          if (v[0]) pictureQuality.set(v[0] as Quality);
        }}
      >
        {qualities.map((q) => (
          <ToggleGroupItem key={q} value={q}>
            {t(`quality.option.${q}`)}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    </Field>
  );
}

// LocalPathClickField chooses what clicking a local Node's path link does in
// the macOS desktop app.
function LocalPathClickField() {
  const t = useMessages();
  const action = useSyncExternalStore(localPathClick.subscribe, () => localPathClick.action);
  return (
    <Field orientation="responsive">
      <FieldTitle id="settings-local-path">{t("localPath.title")}</FieldTitle>
      <ToggleGroup
        size="sm"
        variant="outline"
        spacing={0}
        aria-labelledby="settings-local-path"
        value={[action]}
        onValueChange={(v: string[]) => {
          if (v[0]) localPathClick.set(v[0] as LocalPathAction);
        }}
      >
        {localPathActions.map((a) => (
          <ToggleGroupItem key={a} value={a}>
            {t(`localPath.option.${a}`)}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    </Field>
  );
}
