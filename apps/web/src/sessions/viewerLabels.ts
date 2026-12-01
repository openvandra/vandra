import type { CodeViewerLabels } from "@/components/code-viewer";
import type { ViewerLabels } from "@/components/viewer";
import { t } from "../shared/messages.ts";

export const viewerLabels = () =>
  ({
    back: t("app.back"),
    forward: t("preview.forward"),
    path: t("viewer.path"),
    pathAbove: t("viewer.pathAbove"),
    addToChat: t("viewer.addToChat"),
    download: t("viewer.download"),
    more: t("viewer.more"),
    zoomIn: t("viewer.zoomIn"),
    zoomOut: t("viewer.zoomOut"),
    zoom: t("viewer.zoom"),
    fit: t("viewer.fit"),
    filter: t("viewer.filter"),
    clearFilter: t("viewer.clearFilter"),
    find: t("viewer.find"),
    previousMatch: t("viewer.previousMatch"),
    nextMatch: t("viewer.nextMatch"),
    closeFind: t("viewer.closeFind"),
    unsupported: t("viewer.unsupported"),
    unsupportedDescription: t("viewer.unsupportedDescription"),
    previous: t("viewer.previous"),
    next: t("viewer.next"),
    among: (index, count) => t("viewer.among", { index, count }),
    edits: t("viewer.edits"),
    moveEdits: t("viewer.moveEdits"),
  }) satisfies ViewerLabels;

export const codeViewerLabels = () =>
  ({
    find: t("viewer.find"),
    findHint: t("viewer.findHint"),
    previous: t("viewer.previousMatch"),
    next: t("viewer.nextMatch"),
    closeFind: t("viewer.closeFind"),
    matches: (shown, n) => t("commands.of", { shown, n }),
    noMatches: t("viewer.noMatches"),
    line: (n) => t("code.lineNumber", { n }),
    wrap: t("markdown.wrap"),
    format: t("viewer.format"),
    fold: t("viewer.fold"),
    unfold: t("viewer.unfold"),
    copy: t("code.copy"),
    copied: t("markdown.tableCopied"),
    lines: (n) => t(n === 1 ? "markdown.line" : "markdown.lines", { n }),
  }) satisfies CodeViewerLabels;
