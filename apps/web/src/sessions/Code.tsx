import type { BrowserPage } from "@/components/browser";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockCopyButton,
  type CodeBlockCopyButtonLabels,
  CodeBlockFooter,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { useHighlightedCode } from "@/hooks/use-highlighted-code";
import { t } from "../shared/messages.ts";
import { OpenBeside } from "./OpenBeside.tsx";
import { useShow } from "./preview.tsx";

// Code is a block of code or terminal output ("ansi"), highlighted.
export function Code({
  code,
  language,
  title,
  note,
  page,
}: {
  code: string;
  language: string;
  title?: string;
  // note follows the code, e.g. that it was cut short.
  note?: string;
  // page is what opening it beside the conversation shows.
  page?: BrowserPage;
}) {
  const show = useShow();
  const lines = useHighlightedCode(code, language);
  return (
    <CodeBlock size="sm" lines={12}>
      <CodeBlockHeader>
        <CodeBlockTitle>{title ?? language}</CodeBlockTitle>
        <CodeBlockActions>
          {show && page && <OpenBeside onClick={() => show(page)} />}
          <CodeBlockCopyButton
            value={code}
            labels={
              {
                copy: t("code.copy"),
                copied: t("turn.copied"),
                failed: t("copy.failed"),
              } satisfies CodeBlockCopyButtonLabels
            }
          />
        </CodeBlockActions>
      </CodeBlockHeader>
      <CodeBlockContent>
        {lines.map((line, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: lines are appended, never moved.
          <CodeBlockLine key={i}>{line}</CodeBlockLine>
        ))}
      </CodeBlockContent>
      {note && <CodeBlockFooter>{note}</CodeBlockFooter>}
    </CodeBlock>
  );
}
