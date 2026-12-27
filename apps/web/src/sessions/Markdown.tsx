import {
  type ComponentProps,
  createContext,
  isValidElement,
  memo,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
} from "react";
import { type Components, defaultComponents, defaultRemarkPlugins } from "streamdown";
import { Markdown as Rendered } from "@/components/markdown";
import { useMessages } from "../shared/useMessages.ts";
import { remarkFileLinks } from "./fileLinks.ts";
import { LocalPathLink, LocalPathShowing } from "./LocalPathLink.tsx";
import { localLinkPath } from "./localLinkPath.ts";
import { markdownProps } from "./markdownProps.ts";
import { useShow, webPage } from "./preview.tsx";
import {
  maskRefs,
  newNonce,
  refLink,
  refLinkProtocol,
  refsByNonce,
  remarkRefs,
} from "./refMarkdown.ts";
import { SentMention } from "./SentMention.tsx";
import { originalWebLink, remarkPassiveMarkdown } from "./translation.ts";
import { remarkUriLinks } from "./uriLinks.ts";
import { codePage } from "./viewers.tsx";

const Link = defaultComponents.a;

// PreviewLink opens a web link beside the conversation; a click with a
// modifier, or a link the panel may not show, does what the browser does.
// A link to a conversation or an agent is its chip, as in a sent message.
function PreviewLink(props: ComponentProps<typeof Link>) {
  const show = useShow();
  const canShow = useContext(LocalPathShowing);
  if (typeof props.href === "string" && props.href.startsWith(`${refLinkProtocol}:`)) {
    const span = refLink(props.href);
    return span ? <SentMention id={span.source} /> : props.children;
  }
  if (typeof props.href === "string" && props.href.startsWith("vandra://")) {
    return <SentMention id={props.href} label={linkText(props.children)} />;
  }
  const path = typeof props.href === "string" ? localLinkPath(props.href) : undefined;
  if (path) {
    return (
      <LocalPathLink path={path} show={canShow}>
        {props.children}
      </LocalPathLink>
    );
  }
  return (
    <span
      onClickCapture={(e) => {
        const page = props.href ? webPage(props.href) : undefined;
        if (!show || !page || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
          return;
        e.preventDefault();
        e.stopPropagation();
        show(page);
      }}
    >
      <Link {...props} />
    </span>
  );
}

const components: Components = { a: PreviewLink };

const Original = createContext("");

// Keep the same sanitizer, block renderer and code formatting. A cached
// translation cannot request media, open a local path or create app links.
function OriginalLink(props: ComponentProps<typeof Link>) {
  const source = useContext(Original);
  return typeof props.href === "string" && originalWebLink(props.href, source) ? (
    <Link {...props} target="_blank" rel="noopener noreferrer" />
  ) : (
    props.children
  );
}

const translatedComponents: Components = {
  a: OriginalLink,
  img: ({ alt }) => alt ?? null,
  video: () => null,
  audio: () => null,
  source: () => null,
  iframe: () => null,
};

// Vandra's own addresses are links too: to conversations and agents, and
// the tags of a text.
const appLinks = ["vandra", refLinkProtocol];

// linkText is a link's words, as Markdown gave them.
function linkText(children: ReactNode): string {
  if (typeof children === "string" || typeof children === "number") return String(children);
  if (Array.isArray(children)) return children.map(linkText).join("");
  if (isValidElement<{ children?: ReactNode }>(children)) return linkText(children.props.children);
  return "";
}

// Links stay links, so they open as the reader's browser opens them; a
// web link opens beside the conversation.
const noLinkCheck = { enabled: false };

// Markdown renders an agent's text, streaming or not.
export const Markdown = memo(function Markdown({
  text,
  streaming,
  showPaths = false,
  source,
}: {
  source?: string | undefined;
  text: string;
  streaming: boolean;
  /** Its local paths show in Finder on a press, where the workspace allows. */
  showPaths?: boolean;
}) {
  useMessages();
  const translated = source !== undefined;
  const local = useContext(LocalPathShowing);
  const show = useShow();
  // The nonce is this text's for as long as it shows, so a streaming text
  // keeps one parser.
  const nonce = useMemo(newNonce, []);
  const masked = useMemo(
    () => (translated ? { text, spans: [] } : maskRefs(text, nonce, streaming)),
    [text, nonce, streaming, translated],
  );
  if (masked.spans.length) refsByNonce.set(nonce, masked);
  else refsByNonce.delete(nonce);
  useEffect(() => () => void refsByNonce.delete(nonce), [nonce]);
  const remarkPlugins = useMemo(
    (): NonNullable<ComponentProps<typeof Rendered>["remarkPlugins"]> =>
      translated
        ? [...Object.values(defaultRemarkPlugins), remarkPassiveMarkdown]
        : [
            ...Object.values(defaultRemarkPlugins),
            // Before tags are put back, so a tag's own words stay as written.
            remarkUriLinks,
            remarkFileLinks,
            [remarkRefs, { nonce }],
          ],
    [nonce, translated],
  );
  return (
    <Original value={source ?? ""}>
      <LocalPathShowing.Provider value={local && showPaths && !translated}>
        <Rendered
          mode={streaming ? "streaming" : "static"}
          isAnimating={streaming}
          components={translated ? translatedComponents : components}
          linkSafety={noLinkCheck}
          linkProtocols={translated ? undefined : appLinks}
          remarkPlugins={remarkPlugins}
          {...markdownProps()}
          {...(show && !translated
            ? { onOpenCode: ({ code, language, title }) => show(codePage(code, language, title)) }
            : {})}
        >
          {masked.text}
        </Rendered>
      </LocalPathShowing.Provider>
    </Original>
  );
});
