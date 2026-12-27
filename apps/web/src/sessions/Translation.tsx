import { GlobeIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type CommandOutcome, Failure, type Remote } from "@openvandra/keywire/state";
import {
  API,
  command,
  type Provider,
  ProviderKind,
  type QueuedMessage,
  type TranslationCopy,
  type TranslationSettings,
} from "@vandra/app";
import { createContext, type ReactNode, use, useState, useSyncExternalStore } from "react";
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
import { Textarea } from "@/components/ui/textarea";
import { Masked } from "../shared/Masked.tsx";
import { getMessageLocale } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { Answer } from "./Answer.tsx";
import { outgoingCopy, replyCopy, type SteerOccurrence, translatedBody } from "./translation.ts";
import {
  beginEdit,
  currentEdits,
  editKey,
  editLimitReached,
  submitEdit,
  subscribeEdits,
  type TranslationEdit,
  updateEdit,
} from "./translationEdits.ts";
import {
  languageChoice,
  languageCode,
  languageInput,
  languageLabel,
  translationLanguages,
} from "./translationLanguages.ts";

export const TranslationCopies = createContext<readonly TranslationCopy[]>([]);
const TranslatingReplies = createContext(false);
const EditScope = createContext({ node: "", expiresMs: 0n });
const chat = "openai.chat_completions";

export function TranslationView({
  node,
  expiresMs = 0n,
  settings,
  copies,
  children,
}: {
  node: string;
  expiresMs?: bigint;
  settings: TranslationSettings | undefined;
  copies: readonly TranslationCopy[];
  children: ReactNode;
}) {
  return (
    <TranslatingReplies.Provider value={settings?.mine !== settings?.ai}>
      <TranslationCopies value={copies}>
        <EditScope value={{ node, expiresMs }}>{children}</EditScope>
      </TranslationCopies>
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

export function useTranslationEdits(session: string) {
  const { node, expiresMs } = use(EditScope);
  const [full, setFull] = useState(false);
  const edits = useSyncExternalStore(subscribeEdits, currentEdits);
  return {
    get: (id: bigint) => edits.get(editKey(node, session, id)),
    full: full && editLimitReached(edits),
    open: (entry: QueuedMessage) =>
      setFull(!beginEdit(editKey(node, session, entry.id), entry, expiresMs)),
  };
}

export function QueueEditor({
  client,
  session,
  entry,
  edit,
  plain,
}: {
  client: Remote;
  session: string;
  entry: QueuedMessage;
  edit: TranslationEdit;
  plain?:
    | {
        save: (text: string) => Promise<CommandOutcome>;
        move: (text: string) => Promise<CommandOutcome>;
      }
    | undefined;
}) {
  const t = useMessages();
  const { text, waiting, error } = edit;
  const disabled = waiting || (!text.trim() && !entry.attachments.length);
  function save() {
    if (disabled) return;
    if (plain) return void submitEdit(edit, plain.save);
    const attempt = entry.translation?.attempt;
    if (!attempt) return;
    void submitEdit(edit, async (text) => {
      await command(client, API.queueEdit, { sessionId: session, id: entry.id, attempt, text });
    });
  }
  return (
    <div className="grid gap-2">
      {edit.attempt !== entry.translation?.attempt && (
        <div role="status">
          <p>{t("translation.updated")}</p>
          <p className="whitespace-pre-wrap wrap-anywhere">
            <Masked value={entry.text} />
          </p>
        </div>
      )}
      <Textarea
        aria-label={t("queue.edit")}
        value={text}
        disabled={waiting}
        onChange={(event) => updateEdit(edit, { text: event.target.value })}
        onKeyDown={(event) => {
          if (!plain || event.nativeEvent.isComposing) return;
          if (event.key === "Enter" && !event.shiftKey) {
            event.preventDefault();
            save();
          } else if (event.key === "Escape") {
            event.preventDefault();
            updateEdit(edit, "cancel");
          }
        }}
      />
      {error && <PrivateError role="alert">{error}</PrivateError>}
      <div className="flex gap-2">
        <Button type="button" size="sm" disabled={disabled} onClick={save}>
          {t("dialog.save")}
        </Button>
        {plain && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={disabled}
            onClick={() => void submitEdit(edit, plain.move)}
          >
            {t("queue.moveToComposer")}
          </Button>
        )}
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={waiting}
          onClick={() => updateEdit(edit, "cancel")}
        >
          {t("dialog.cancel")}
        </Button>
      </div>
    </div>
  );
}

export function TranslationState({
  client,
  session,
  id,
  attempt,
  failed,
  entry,
  text,
}: {
  client: Remote;
  session: string;
  id: bigint;
  attempt: string;
  failed: boolean;
  entry?: QueuedMessage | undefined;
  text?: string;
}) {
  const t = useMessages();
  const [waiting, setWaiting] = useState(false);
  const [unknown, setUnknown] = useState(false);
  const [rejected, setRejected] = useState(false);
  const edits = useTranslationEdits(session);
  const editing = edits.get(id);
  async function resolve(original: boolean, action?: "remove") {
    if (waiting) return;
    setWaiting(true);
    try {
      if (action && entry) {
        await command(client, API.queueRemove, { sessionId: session, id, run: false });
      } else
        await command(client, API.queueTranslate, { sessionId: session, id, attempt, original });
    } catch (error) {
      if (error instanceof Failure) setRejected(true);
      else setUnknown(true);
    } finally {
      setWaiting(false);
    }
  }
  if (editing && entry && failed) {
    return <QueueEditor client={client} session={session} entry={entry} edit={editing} />;
  }
  return (
    <div className="grid gap-1 text-sm" role="status">
      {text && (
        <span className="whitespace-pre-wrap wrap-anywhere">
          <Masked value={text} />
        </span>
      )}
      {edits.full && <PrivateError role="alert">{t("queue.editLimit")}</PrivateError>}
      {unknown ? (
        <span>{t("translation.unknown")}</span>
      ) : failed ? (
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-destructive">
            {t(
              rejected
                ? "translation.rejected"
                : entry?.translation?.unclosedFence
                  ? "translation.unclosedFence"
                  : "translation.failed",
            )}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={waiting}
            onClick={() => void resolve(false)}
          >
            {t("translation.retry")}
          </Button>
          <Button size="sm" variant="ghost" disabled={waiting} onClick={() => void resolve(true)}>
            {t("translation.sendOriginal")}
          </Button>
          {entry && (
            <Button size="sm" variant="ghost" disabled={waiting} onClick={() => edits.open(entry)}>
              {t("queue.edit")}
            </Button>
          )}
          {entry && (
            <Button
              size="sm"
              variant="ghost"
              disabled={waiting}
              onClick={() => void resolve(false, "remove")}
            >
              {t("queue.remove")}
            </Button>
          )}
        </div>
      ) : (
        <span className="text-muted-foreground">{t("translation.sending")}</span>
      )}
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
