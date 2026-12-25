import { FolderGitIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { type Directories, listDirectories } from "@vandra/app";
import { createElement } from "react";
import type { ViewerFile } from "@/components/files-viewer";
import { t } from "../shared/messages.ts";
import { folderError } from "./folderNavigation.ts";
import { childPath, folderPath, parentOf } from "./folders.ts";

type State = {
  folder: ViewerFile;
  selected: string | null;
  hidden: boolean;
  loading: boolean;
  choosing: boolean;
  error: string;
  partial: boolean;
};

export function projectFolders(client: Remote) {
  let state: State = {
    folder: { id: "", name: "", directory: true },
    selected: null,
    hidden: false,
    loading: true,
    choosing: false,
    error: "",
    partial: false,
  };
  let revision = 0;
  let home = "";
  const listings = new Map<string, Directories>();
  const listeners = new Set<() => void>();
  const update = (patch: Partial<State>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener();
  };
  const tree = (path: string, seen = new Set<string>()): ViewerFile => {
    const listing = listings.get(path);
    const name = path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;
    if (seen.has(path) || !listing) return { id: path, name, directory: true };
    const next = new Set([...seen, path]);
    return {
      id: path,
      name,
      directory: true,
      children: listing.dirs.map((dir) => ({
        ...tree(childPath(path, dir.name), next),
        // An icon rather than a description, which would take a narrow
        // column's room from the name.
        ...(dir.repository ? { icon: repositoryIcon() } : {}),
      })),
    };
  };
  const keep = (listing: Directories) => {
    if (!listings.has(listing.path) && listings.size >= 32) return false;
    home = listing.home;
    listings.delete(listing.path);
    listings.set(listing.path, listing);
    return true;
  };
  const expandHome = (path: string) =>
    path === "~" ? home : path.startsWith("~/") ? home + path.slice(1) : path;
  const navigate = async (path: string, initial = false) => {
    if (!initial && state.loading) return;
    const request = ++revision;
    if (initial) update({ loading: true, error: "" });
    try {
      if (!home && path.startsWith("~")) keep(await listDirectories(client, "", state.hidden));
      if (request !== revision) return;
      const absolute = expandHome(path);
      let listing: Directories;
      try {
        listing = await listDirectories(client, absolute, state.hidden);
      } catch (error) {
        // The panel asks for partial paths as they are typed. Keep the
        // existing tree until a real directory is resolved.
        if (!(error instanceof Failure) || !["not_found", "invalid"].includes(error.code))
          throw error;
        if (!initial) return;
        listing = await listDirectories(client, parentOf(absolute), state.hidden);
      }
      if (request !== revision) return;
      listings.clear();
      keep(listing);
      update({
        folder: tree(listing.path),
        selected: listing.path,
        loading: false,
        error: "",
        partial: listing.partial,
      });
    } catch (error) {
      if (request === revision) update({ loading: false, error: folderError(error) });
    }
  };
  return {
    getSnapshot: () => state,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    open: (path: string) => navigate(path, true),
    navigate: (path: string) => navigate(path),
    close: () => {
      ++revision;
    },
    select: (folder: ViewerFile) => update({ selected: folder.id }),
    showHidden: (hidden: boolean) => {
      const path = state.selected ?? state.folder.id;
      listings.clear();
      update({ hidden, folder: tree(path), selected: path });
      return navigate(path, true);
    },
    load: async (folder: ViewerFile, { signal }: { signal: AbortSignal }) => {
      if (!folderPath(folder.id)) return;
      const request = revision;
      const hidden = state.hidden;
      try {
        const listing = await listDirectories(client, folder.id, hidden);
        if (signal.aborted || request !== revision) return;
        // A listing has at most 500 children. Cap loaded levels rather
        // than evicting an open one that the panel would load again.
        if (!keep(listing)) {
          update({ error: t("draft.foldersLimit") });
          return;
        }
        update({ folder: tree(state.folder.id), partial: state.partial || listing.partial });
      } catch (error) {
        if (!signal.aborted && request === revision) update({ error: folderError(error) });
      }
    },
    choose: async (
      folder: ViewerFile,
      add: (path: string) => Promise<{ accepted: boolean; message?: string }>,
      close: () => void,
    ) => {
      if (state.loading || state.choosing || !folderPath(folder.id)) return;
      const request = revision;
      update({ choosing: true, error: "" });
      try {
        const out = await add(folder.id);
        if (request !== revision) return;
        update({
          choosing: false,
          error: out.accepted ? "" : out.message || t("folders.rejected"),
        });
        if (out.accepted) close();
      } catch (error) {
        if (request === revision) update({ choosing: false, error: folderError(error) });
      }
    },
  };
}

const repositoryIcon = () =>
  createElement(HugeiconsIcon, {
    icon: FolderGitIcon,
    strokeWidth: 2,
    role: "img",
    "aria-label": t("folders.repository"),
  });
