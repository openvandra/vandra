import type { FilesViewerLabels } from "@/components/files-viewer";
import type { TableViewerLabels } from "@/components/table-viewer";
import { getMessageLocale, t } from "../shared/messages.ts";
import { fileSize } from "./attachments.ts";
import { relative } from "./PastSessions.tsx";

export const fileViewerLabels = () =>
  ({
    name: t("viewer.name"),
    modified: t("viewer.modified"),
    size: t("browser.size"),
    list: t("viewer.list"),
    grid: t("viewer.grid"),
    columns: t("viewer.columns"),
    gallery: t("viewer.gallery"),
    filter: t("viewer.filter"),
    sortBy: t("viewer.sortBy"),
    unsorted: t("viewer.unsorted"),
    loading: t("app.loading"),
    empty: t("viewer.emptyFolder"),
    noMatches: t("viewer.noMatches"),
    searching: t("viewer.searching"),
    open: t("guest.open"),
    searchIn: (folder) => t("viewer.searchIn", { folder }),
    searchHints: t("viewer.searchHints"),
    resultsOf: (shown, n) => t("commands.of", { shown, n }),
    results: (count) => t("viewer.results", { count }),
    backTo: (folder) => t("viewer.backTo", { folder }),
    forwardTo: (folder) => t("viewer.forwardTo", { folder }),
    resizeColumn: (folder) => t("viewer.resizeColumn", { folder }),
    items: (count) => t("viewer.items", { count }),
    changed: (count) => t("viewer.changed", { count }),
    status: (status) => {
      switch (status) {
        case "M":
          return t("viewer.modified");
        case "A":
          return t("viewer.added");
        case "D":
          return t("viewer.deleted");
        case "R":
          return t("viewer.renamed");
        case "U":
          return t("viewer.untracked");
        default:
          return status;
      }
    },
    time: (modified, now) => relative(modified, now, getMessageLocale(), "narrow"),
    bytes: (size) => fileSize(size, true),
  }) satisfies FilesViewerLabels;

export const tableViewerLabels = () =>
  ({
    filter: t("viewer.filterRows"),
    sort: (column, descending) =>
      t(descending ? "viewer.sortDescending" : "viewer.sortAscending", { column }),
    types: { text: t("viewer.text"), number: t("viewer.number") },
    cell: (row, column) => t("viewer.cell", { row, column }),
    sum: (sum) => t("viewer.sum", { sum }),
    rows: (n) => t(n === 1 ? "markdown.row" : "markdown.rows", { n }),
    columns: (n) => t(n === 1 ? "markdown.column" : "markdown.columns", { n }),
    empty: t("viewer.noRows"),
  }) satisfies TableViewerLabels;
