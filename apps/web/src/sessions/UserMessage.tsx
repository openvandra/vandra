import {
  ArrowDownDoubleIcon,
  CheckListIcon,
  File01Icon,
  HourglassIcon,
  MoreHorizontalIcon,
  PencilEdit02Icon,
  RepeatIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { parseRefs } from "@vandra/app";
import { memo, type ReactNode, use } from "react";
import {
  Attachment,
  AttachmentContent,
  AttachmentMedia,
  AttachmentTitle,
} from "@/components/ui/attachment";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Marker, MarkerContent, MarkerIcon } from "@/components/ui/marker";
import {
  UserMessage as Message,
  UserMessageAction,
  UserMessageCommand,
  UserMessageFooter,
  type UserMessageLabels,
  UserMessageText,
  type UserMessageTextLabels,
} from "@/components/user-message";
import { useFold } from "@/hooks/use-fold";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { isCommand } from "./commands.ts";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { SentImageMention, SentImages } from "./images.tsx";
import { lengthLabels } from "./lengthLabels.ts";
import { messageEnvelope } from "./messageEnvelope.ts";
import type { Entry, ToolImage } from "./model.ts";
import { ReceivedMessage } from "./ReceivedMessage.tsx";
import { retryMessage } from "./retryMessage.ts";
import { SentMention } from "./SentMention.tsx";
import { SelectionMessage, ShareSelectionContext } from "./ShareSelection.tsx";
import { textIndex, userMessageParts } from "./said.ts";
import { SentTranslation, TranslationCopies } from "./Translation.tsx";
import { outgoingCopy } from "./translation.ts";
import { WatchOutput } from "./WatchOutput.tsx";
import { watchResultLabel } from "./watchMessage.ts";

export const UserMessage = memo(function UserMessage({
  entry: e,
  turn,
  footer,
  footerShown = false,
  onEdit,
}: {
  entry: Entry & { kind: "message" };
  turn?: string | undefined;
  // footer says something of the message under it, e.g. what it waits for;
  // footerShown shows it always, not only while the message is pointed at.
  footer?: ReactNode;
  footerShown?: boolean;
  // onEdit, given, edits the message: the conversation is taken back to
  // before it once the edit is sent.
  onEdit?: (id: string) => void;
}) {
  useMessages();
  const [open, setOpen] = useFold(`${e.id}:clamp`, false);
  const copies = use(TranslationCopies);
  const { text, inText: placed, above: baseAbove } = userMessageParts(e.text, e.images);
  const translated = text ? outgoingCopy(copies, text, turn) : undefined;
  const envelope =
    !translated && text && !e.images?.length && !e.files?.length
      ? messageEnvelope(text)
      : undefined;
  // The Node's own message resuming a failed turn is not the user's: a
  // mark of the attempt, as why it failed shows with the failure above.
  const retry = !translated && text ? retryMessage(text) : undefined;
  if (retry)
    return (
      <SelectionMessage id={e.id} user>
        <Marker role="status">
          <MarkerIcon>
            <HugeiconsIcon icon={RepeatIcon} strokeWidth={2} />
          </MarkerIcon>
          <MarkerContent>{t("retry.label", { n: retry.attempt, of: retry.of })}</MarkerContent>
        </Marker>
      </SelectionMessage>
    );
  const watch = e.watch;
  if (watch)
    return (
      <SelectionMessage id={e.id} user>
        <div className="grid min-w-0 gap-2">
          <Marker>
            <MarkerIcon>
              <HugeiconsIcon icon={HourglassIcon} strokeWidth={2} />
            </MarkerIcon>
            <MarkerContent>
              {watch.name} · {watchResultLabel(watch.reason)}
              {watch.exit !== undefined && ` · ${t("watch.exit", { code: watch.exit })}`}
            </MarkerContent>
          </Marker>
          {watch.output && <WatchOutput output={watch.output} />}
        </div>
      </SelectionMessage>
    );
  // Images placed in the text show there; the rest above it.
  const inText = translated ? [] : placed;
  const above = translated ? (e.images ?? []) : baseAbove;
  if (envelope)
    return (
      <SelectionMessage id={e.id} user>
        <div className="grid gap-2">
          <GuestAttribution guest={e.guest} />
          <ReceivedMessage
            envelope={envelope}
            {...(e.timeMs !== undefined ? { timeMs: e.timeMs } : {})}
          />
          <ShareMessageMenu id={e.id} live={e.live} />
        </div>
      </SelectionMessage>
    );
  return (
    <SelectionMessage id={e.id} user>
      <Message
        aria-busy={e.live}
        headingLevel={2}
        labels={{ author: t("message.author") } satisfies UserMessageLabels}
      >
        <GuestAttribution guest={e.guest} />
        {above.length > 0 && <SentImages images={above} />}
        {e.files &&
          keyedFiles(e.files).map(({ name, key }) => (
            <Attachment key={key} size="sm" className="self-end">
              <AttachmentMedia>
                <HugeiconsIcon icon={File01Icon} strokeWidth={2} />
              </AttachmentMedia>
              <AttachmentContent>
                <AttachmentTitle>{name}</AttachmentTitle>
              </AttachmentContent>
            </Attachment>
          ))}
        {text && !e.images?.length && !e.files?.length && !translated && isCommand(text) ? (
          <UserMessageCommand>{text}</UserMessageCommand>
        ) : (
          text && (
            <UserMessageText
              open={open}
              onOpenChange={setOpen}
              labels={
                {
                  title: t("message.yours"),
                  open: t("answer.open"),
                  more: t("markdown.more"),
                  less: t("markdown.less"),
                  collapse: t("markdown.collapse"),
                  ...lengthLabels,
                } satisfies UserMessageTextLabels
              }
            >
              <SentTranslation source={text} turn={turn}>
                <SentText text={text} images={inText} all={e.images ?? []} />
              </SentTranslation>
            </UserMessageText>
          )
        )}
        {e.viaToken !== undefined && (
          <UserMessageFooter className="opacity-100">
            <span>{t("message.viaToken", { name: e.viaToken })}</span>
          </UserMessageFooter>
        )}
        {/* Under it, as for any length or none: what it says of it, and
            what can be done with it. */}
        <UserMessageFooter {...(footerShown && { className: "opacity-100" })}>
          {footer}
          {onEdit && (
            <UserMessageAction label={t("message.edit")} onClick={() => onEdit(e.id)}>
              <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
            </UserMessageAction>
          )}
          <SentActions id={e.id} text={text} live={e.live} />
        </UserMessageFooter>
      </Message>
    </SelectionMessage>
  );
});

// SentActions are what can be done with a sent message: copy its text,
// and share it with those after it.
export function SentActions({ id, text, live }: { id: string; text: string; live: boolean }) {
  return (
    <>
      {text.trim() !== "" && (
        <CopyButton
          value={text}
          labels={{ copy: t("start.copy"), copied: t("turn.copied"), failed: t("copy.failed") }}
        />
      )}
      <ShareMessageMenu id={id} live={live} />
    </>
  );
}

export function ShareMessageMenu({ id, live }: { id: string; live: boolean }) {
  const selection = use(ShareSelectionContext);
  if (!selection?.available.has(id) || live) return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Button size="icon-sm" variant="ghost" aria-label={t("turn.more")} />}
      >
        <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem onClick={() => selection.start(id)}>
          <HugeiconsIcon icon={CheckListIcon} strokeWidth={2} />
          {t("share.selection")}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => selection.from(id)}>
          <HugeiconsIcon icon={ArrowDownDoubleIcon} strokeWidth={2} />
          {t("share.fromHere")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// keyedFiles keys names apart, the same name sent twice too.
export const keyedFiles = (names: string[]) => {
  const seen = new Map<string, number>();
  return names.map((name) => {
    const n = seen.get(name) ?? 0;
    seen.set(name, n + 1);
    return { name, key: `${name}#${n}` };
  });
};

// SentText is a sent message's text with its mentions and images, those
// of all placed in it, as the composer showed them.
function SentText({ text, images, all }: { text: string; images: ToolImage[]; all: ToolImage[] }) {
  const cuts = images
    .map((image) => ({ image, at: textIndex(text, image.at ?? 0) }))
    .sort((a, b) => a.at - b.at);
  const out: ReactNode[] = [];
  let pos = 0;
  for (const { image, at } of cuts) {
    if (at > pos) out.push(<SentRefs key={`t${pos}`} text={text.slice(pos, at)} />);
    pos = Math.max(pos, at);
    const n = all.indexOf(image) + 1;
    out.push(<SentImageMention key={`i${n}`} image={image} n={n} of={all.length} />);
  }
  if (pos < text.length) out.push(<SentRefs key={`t${pos}`} text={text.slice(pos)} />);
  return out;
}

// SentRefs is text with its mentions as the composer showed them: a new
// conversation's agent, or a conversation.
function SentRefs({ text }: { text: string }) {
  return parseRefs(text).map((part, i) =>
    part.tag ? (
      // biome-ignore lint/suspicious/noArrayIndexKey: parts keep their order.
      <SentMention key={i} id={part.source} />
    ) : (
      part.source
    ),
  );
}
