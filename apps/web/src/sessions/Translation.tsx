import { GlobeIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Failure, type Remote } from "@openvandra/keywire/state";
import {
  API,
  type AppCommands,
  command,
  type Provider,
  ProviderKind,
  type QueuedMessage,
  type SentFile,
  type TranslationCopy,
  type TranslationSettings,
} from "@vandra/app";
import { createContext, type ReactNode, use, useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Masked } from "../shared/Masked.tsx";
import { getMessageLocale } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { Answer } from "./Answer.tsx";
import { unqueueForEdit } from "./QueuedMessages.tsx";
import { outgoingCopy, replyCopy, type SteerOccurrence, translatedBody } from "./translation.ts";
import {
  languageChoice,
  languageCode,
  languageInput,
  languageLabel,
  translationLanguages,
} from "./translationLanguages.ts";

export const TranslationCopies = createContext<readonly TranslationCopy[]>([]);
const TranslatingReplies = createContext(false);
const chat = "openai.chat_completions";

export function TranslationView({
  settings,
  copies,
  children,
}: {
  settings: TranslationSettings | undefined;
  copies: readonly TranslationCopy[];
  children: ReactNode;
}) {
  return (
    <TranslatingReplies.Provider value={settings?.mine !== settings?.ai}>
      <TranslationCopies value={copies}>{children}</TranslationCopies>
    </TranslatingReplies.Provider>
  );
}

type SettingsProps = {
  client: Remote;
  session: string;
  current: TranslationSettings | undefined;
  providers: Provider[];
  preferred: string;
};

export function TranslationButton(props: SettingsProps) {
  const t = useMessages();
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        size={props.current ? "sm" : "icon-sm"}
        variant={props.current ? "secondary" : "ghost"}
        aria-label={t("translation.title")}
        title={t("translation.title")}
        onClick={() => setOpen(true)}
      >
        <HugeiconsIcon icon={GlobeIcon} strokeWidth={2} />
        {props.current && (
          <span className="max-w-44 truncate">
            {languageLabel(props.current.mine)} ↔ {languageLabel(props.current.ai)}
          </span>
        )}
      </Button>
      {open && <TranslationDialog {...props} close={() => setOpen(false)} />}
    </>
  );
}

function LanguageField({
  id,
  label,
  value,
  onChange,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const t = useMessages();
  const [custom, setCustom] = useState(!languageChoice(value));
  const items = [...translationLanguages, { value: "custom", label: t("translation.other") }];
  return (
    <Field className="min-w-0">
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Select
        items={items}
        value={custom ? "custom" : value}
        onValueChange={(choice) => {
          if (!choice) return;
          setCustom(choice === "custom");
          onChange(choice === "custom" ? "" : choice);
        }}
      >
        <SelectTrigger className="w-full min-w-0" aria-label={label} id={id}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {custom && (
        <>
          <Input
            aria-label={`${label} · ${t("translation.custom")}`}
            placeholder={t("translation.custom")}
            value={value}
            onChange={(e) => onChange(e.target.value)}
          />
          {value.trim() && !languageCode(value) && (
            <FieldDescription>{t("translation.invalid")}</FieldDescription>
          )}
        </>
      )}
    </Field>
  );
}

function TranslationDialog({
  client,
  session,
  current,
  providers,
  preferred,
  close,
}: SettingsProps & { close: () => void }) {
  const t = useMessages();
  const endpoints = providers.filter(
    (p) => p.kind === ProviderKind.ENDPOINT && p.dialects.includes(chat),
  );
  const first = endpoints.find((p) => p.id === (current?.provider || preferred)) ?? endpoints[0];
  const [provider, setProvider] = useState(current?.provider ?? first?.id ?? "");
  const selected = endpoints.find((p) => p.id === provider);
  const [model, setModel] = useState(
    current?.model ?? first?.models[chat]?.ids[0] ?? first?.listed[chat]?.ids[0] ?? "",
  );
  const [mine, setMine] = useState(() => languageInput(current?.mine ?? getMessageLocale()));
  const [ai, setAI] = useState(() => languageInput(current?.ai ?? "en"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  const mineCode = languageCode(mine);
  const aiCode = languageCode(ai);
  async function save(disable: boolean) {
    if (busy || (!disable && (!mineCode || !aiCode))) return;
    setBusy(true);
    try {
      await command(client, API.sessionTranslation, {
        sessionId: session,
        ...(disable
          ? { disable: true }
          : {
              settings: {
                mine: mineCode ?? "",
                ai: aiCode ?? "",
                provider,
                model: model.trim(),
                revision: selected?.updatedMs ?? 0n,
              },
            }),
      });
      close();
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }
  const items = endpoints.map((p) => ({ label: p.name, value: p.id }));
  return (
    <FieldDialog
      open
      onOpenChange={(next) => {
        if (!next) close();
      }}
      title={t("translation.title")}
      pending={busy}
      description={t("translation.intro")}
      labels={{
        save: t(current ? "dialog.save" : "translation.enable"),
        cancel: t("dialog.cancel"),
      }}
      onSave={() => void save(false)}
      canSave={!!selected && !!model.trim() && !!mineCode && !!aiCode}
    >
      <div className="grid grid-cols-2 gap-3">
        <LanguageField id="mine" label={t("translation.mine")} value={mine} onChange={setMine} />
        <LanguageField id="ai" label={t("translation.ai")} value={ai} onChange={setAI} />
      </div>
      <FieldDescription>{t("translation.shared")}</FieldDescription>
      {items.length > 0 ? (
        <>
          <Field>
            <FieldLabel>{t("translation.provider")}</FieldLabel>
            <Select
              items={items}
              value={provider}
              onValueChange={(id) => {
                const p = endpoints.find((v) => v.id === id);
                if (p) {
                  setProvider(p.id);
                  setModel(p.models[chat]?.ids[0] ?? p.listed[chat]?.ids[0] ?? "");
                }
              }}
            >
              <SelectTrigger className="w-full" aria-label={t("translation.provider")}>
                <SelectValue>{selected?.name ?? t("translation.choose")}</SelectValue>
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
          <Field>
            <FieldLabel htmlFor="translation-model">{t("usage.model")}</FieldLabel>
            <Input
              id="translation-model"
              value={model}
              onChange={(e) => setModel(e.target.value)}
            />
          </Field>
          {selected && (
            <FieldDescription>
              {t("translation.cost", {
                provider: selected.name,
                model: model || t("translation.model"),
              })}
            </FieldDescription>
          )}
        </>
      ) : (
        <FieldDescription>{t("translation.setup")}</FieldDescription>
      )}
      {current && <FieldDescription>{t("translation.hold")}</FieldDescription>}
      {current && (
        <Button type="button" variant="outline" disabled={busy} onClick={() => void save(true)}>
          {t("translation.disable")}
        </Button>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {t("translation.error")}
        </p>
      )}
    </FieldDialog>
  );
}

export function TranslationState({
  client,
  commands,
  session,
  entry,
  showText = false,
  onLoad,
}: {
  client: Remote;
  commands: AppCommands;
  session: string;
  entry: QueuedMessage;
  showText?: boolean;
  onLoad: (text: string, attachments: SentFile[]) => void;
}) {
  const t = useMessages();
  const [waiting, setWaiting] = useState(false);
  const [error, setError] = useState("");
  const draft = entry.translation;
  if (!draft) return null;
  const { attempt, failed } = draft;
  async function resolve(action: "move" | "remove" | "retry" | "original") {
    if (waiting) return;
    setWaiting(true);
    try {
      if (action === "move" || action === "remove") {
        const out =
          action === "move"
            ? await unqueueForEdit(commands, session, entry, onLoad)
            : await commands.unqueue(session, entry.id, false);
        if (!out.accepted) setError(t("command.rejected", { message: out.message }));
      } else {
        await command(client, API.queueTranslate, {
          sessionId: session,
          id: entry.id,
          attempt,
          original: action === "original",
        });
      }
    } catch (error) {
      setError(t(error instanceof Failure ? "translation.rejected" : "translation.unknown"));
    } finally {
      setWaiting(false);
    }
  }
  return (
    <div className="grid gap-1 text-sm" role="status">
      {showText && (
        <span className="whitespace-pre-wrap wrap-anywhere">
          <Masked value={entry.text} />
        </span>
      )}
      {draft.result && draft.result !== entry.text && (
        <span className="whitespace-pre-wrap wrap-anywhere">
          <Masked value={draft.result} />
        </span>
      )}
      {error && <PrivateError role="alert">{error}</PrivateError>}
      <div className="flex flex-wrap items-center gap-2">
        {failed ? (
          <>
            <span className="text-destructive">
              {t(draft.unclosedFence ? "translation.unclosedFence" : "translation.failed")}
            </span>
            <Button
              size="sm"
              variant="outline"
              disabled={waiting}
              onClick={() => void resolve("retry")}
            >
              {t("translation.retry")}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={waiting}
              onClick={() => void resolve("original")}
            >
              {t("translation.sendOriginal")}
            </Button>
          </>
        ) : (
          <span className="text-muted-foreground">{t("translation.sending")}</span>
        )}
        {!draft.result && (
          <>
            <Button
              size="sm"
              variant="ghost"
              disabled={waiting}
              onClick={() => void resolve("move")}
            >
              {t("queue.moveToComposer")}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={waiting}
              onClick={() => void resolve("remove")}
            >
              {t("queue.remove")}
            </Button>
          </>
        )}
      </div>
    </div>
  );
}

export function DeliveryNotice({
  client,
  session,
  copy,
}: {
  client: Remote;
  session: string;
  copy: TranslationCopy;
}) {
  const t = useMessages();
  const [waiting, setWaiting] = useState(false);
  const [error, setError] = useState("");
  async function dismiss() {
    setWaiting(true);
    try {
      await command(client, API.queueTranslate, {
        sessionId: session,
        id: copy.entry,
        dismiss: true,
      });
    } catch (error) {
      setError(t(error instanceof Failure ? "translation.rejected" : "translation.unknown"));
    } finally {
      setWaiting(false);
    }
  }
  return (
    <div className="grid min-w-0 gap-1 text-sm">
      <p role="status" className="text-muted-foreground">
        {t(copy.uncertain ? "translation.unknown" : "translation.delivering")}
      </p>
      <p className="whitespace-pre-wrap wrap-anywhere" dir="auto">
        <Masked value={copy.text} />
      </p>
      {error && <PrivateError role="alert">{error}</PrivateError>}
      {copy.uncertain && (
        <Button
          size="xs"
          variant="ghost"
          className="justify-self-start"
          disabled={waiting}
          onClick={() => void dismiss()}
        >
          {t("prompt.dismiss")}
        </Button>
      )}
    </div>
  );
}

export function SentTranslation({
  source,
  turn,
  steer,
  children,
}: {
  source: string;
  turn?: string | undefined;
  steer?: SteerOccurrence | undefined;
  children?: ReactNode;
}) {
  const t = useMessages();
  const copy = outgoingCopy(use(TranslationCopies), source, turn, steer);
  const [show, setShow] = useState(false);
  if (!copy || copy.text === source) return children ?? <Masked value={source} />;
  return (
    <span className="grid min-w-0 gap-1 whitespace-pre-wrap wrap-anywhere">
      <span dir="auto">
        <Masked value={copy.text} />
      </span>
      <Button
        variant="ghost"
        size="xs"
        className="justify-self-end text-muted-foreground"
        aria-expanded={show}
        onClick={() => setShow(!show)}
      >
        {t(show ? "translation.hideSent" : "translation.showSent")}
      </Button>
      {show && (
        <span dir="auto" className="text-muted-foreground">
          <Masked value={source} />
        </span>
      )}
    </span>
  );
}

export function TranslatedReply({
  item,
  text,
  live,
}: {
  item: string;
  text: string;
  live: boolean;
}) {
  const t = useMessages();
  const copy = replyCopy(use(TranslationCopies), item, text);
  const [original, setOriginal] = useState(false);
  // Keep the same toolbar height and Answer instance from the first
  // streamed token through the arrival of the first translated block.
  const pending = use(TranslatingReplies) && live;
  const changed = copy && copy.text !== copy.source;
  const translated = copy && !original && (changed || copy.failed);
  return (
    <>
      {(pending || changed || copy?.failed) && (
        <div className="mb-2 flex min-h-6 flex-wrap items-center gap-2 text-muted-foreground text-xs">
          {t(
            copy?.failed && !original
              ? "translation.fallback"
              : original || !changed
                ? "translation.original"
                : "translation.translated",
          )}
          {changed && (
            <Button size="xs" variant="outline" onClick={() => setOriginal(!original)}>
              {t(original ? "translation.showTranslation" : "translation.showOriginal")}
            </Button>
          )}
        </div>
      )}
      <Answer
        text={translated ? translatedBody(copy, text) : text}
        live={live}
        source={translated ? text : undefined}
      />
    </>
  );
}
