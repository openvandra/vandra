import type { ComponentProps } from "react";
import type { Markdown, MarkdownLabels } from "@/components/markdown";
import { formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";

// markdownProps are what every rendered Markdown shares: a message and a
// draft's preview alike.
export const markdownProps = (): Pick<
  ComponentProps<typeof Markdown>,
  "headingOffset" | "labels"
> => ({
  headingOffset: 2,
  labels: {
    wrap: t("markdown.wrap"),
    open: t("preview.open"),
    more: t("markdown.more"),
    less: t("markdown.less"),
    lines: (n) => t(n === 1 ? "markdown.line" : "markdown.lines", { n }),
    collapse: t("markdown.collapse"),
    diagram: t("markdown.diagram"),
    formula: t("markdown.formula"),
    diagramCode: t("markdown.diagramCode"),
    diagramFailed: t("markdown.diagramFailed"),
    table: t("markdown.table"),
    tableSize: (rows, columns) =>
      t("markdown.tableSize", {
        rows: t(rows === 1 ? "markdown.row" : "markdown.rows", { n: rows }),
        columns: t(columns === 1 ? "markdown.column" : "markdown.columns", { n: columns }),
      }),
    tableCopy: t("markdown.tableCopy"),
    tableCopied: t("markdown.tableCopied"),
    tableCopyFailed: t("markdown.tableCopyFailed"),
    tableFullScreen: t("markdown.tableFullScreen"),
    close: t("markdown.close"),
    longRunMore: (n) =>
      n === 1 ? t("markdown.longRunMore1") : t("markdown.longRunMore", { n: formatNumber(n) }),
    longRunCopy: t("markdown.longRunCopy"),
  } satisfies MarkdownLabels,
});
