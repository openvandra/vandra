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
import { LocalPathLink } from "./LocalPathLink.tsx";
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
import { codePage } from "./viewers.tsx";

const Link = defaultComponents.a;

// LocalPathOpening is whether a local path's app or folder may open on a press:
// in a conversation of this Mac's own Node, given by the workspace, and
// then only in the Markdown that asks for it, its agent's answer.
export const LocalPathOpening = createContext(false);

// PreviewLink opens a web link beside the conversation; a click with a
// modifier, or a link the panel may not show, does what the browser does.
// A link to a conversation or an agent is its chip, as in a sent message.
function PreviewLink(props: ComponentProps<typeof Link>) {
  const show = useShow();
  const canOpen = useContext(LocalPathOpening);
  if (typeof props.href === "string" && props.href.startsWith(`${refLinkProtocol}:`)) {
    const span = refLink(props.href);
    return span ? <SentMention id={span.source} /> : <>{props.children}</>;
  }
  if (typeof props.href === "string" && props.href.startsWith("vandra://")) {
    return <SentMention id={props.href} label={linkText(props.children)} />;
  }
  const path = typeof props.href === "string" ? localLinkPath(props.href) : undefined;
  if (path) {
    return (
      <LocalPathLink path={path} open={canOpen}>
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
  openPaths = false,
}: {
  text: string;
  streaming: boolean;
  /** Its local app and folder links open, where the workspace allows. */
  openPaths?: boolean;
}) {
  useMessages();
  const local = useContext(LocalPathOpening);
  const show = useShow();
  // The nonce is this text's for as long as it shows, so a streaming text
  // keeps one parser.
  const nonce = useMemo(newNonce, []);
  const masked = useMemo(() => maskRefs(text, nonce, streaming), [text, nonce, streaming]);
  if (masked.spans.length) refsByNonce.set(nonce, masked);
  else refsByNonce.delete(nonce);
  useEffect(() => () => void refsByNonce.delete(nonce), [nonce]);
  const remarkPlugins = useMemo(
    (): NonNullable<ComponentProps<typeof Rendered>["remarkPlugins"]> => [
      ...Object.values(defaultRemarkPlugins),
      [remarkRefs, { nonce }],
    ],
    [nonce],
  );
  return (
    <LocalPathOpening.Provider value={local && openPaths}>
      <Rendered
        mode={streaming ? "streaming" : "static"}
        isAnimating={streaming}
        components={components}
        linkSafety={noLinkCheck}
        linkProtocols={appLinks}
        {...(masked.spans.length ? { remarkPlugins } : {})}
        {...markdownProps()}
        {...(show
          ? { onOpenCode: ({ code, language, title }) => show(codePage(code, language, title)) }
          : {})}
      >
        {masked.text}
      </Rendered>
    </LocalPathOpening.Provider>
  );
});
