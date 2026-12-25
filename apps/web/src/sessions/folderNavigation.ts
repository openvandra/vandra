import { Failure, type Remote } from "@openvandra/keywire/state";
import { type Directories, listDirectories } from "@vandra/app";
import { t } from "../shared/messages.ts";
import { looksAbsolute } from "./folders.ts";

type FolderOutcome = { accepted: boolean; message?: string };
export type FolderChoice = (
  path: string,
) => void | FolderOutcome | Promise<void> | Promise<FolderOutcome>;

export type FolderState = {
  path: string;
  hidden: boolean;
  listing: Directories | undefined;
  loading: boolean;
  choosing: boolean;
  error: string;
};

export function folderError(error: unknown): string {
  if (error instanceof Failure) {
    if (error.code === "not_found") return t("folders.notFound");
    if (error.code === "invalid") return t("folders.invalid");
  }
  return t("folders.failed", { error: error instanceof Error ? error.message : String(error) });
}

export function folderNavigation(client: Remote) {
  let state: FolderState = {
    path: "",
    listing: undefined,
    hidden: false,
    loading: false,
    choosing: false,
    error: "",
  };
  let revision = 0;
  const listeners = new Set<() => void>();
  const update = (patch: Partial<FolderState>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener();
  };
  const navigate = async (path: string, hidden = state.hidden) => {
    const request = ++revision;
    update({ path, hidden, loading: true, choosing: false, error: "" });
    try {
      const listing = await listDirectories(client, path, hidden);
      if (request !== revision) return;
      update({ listing, path: listing.path, loading: false });
    } catch (error) {
      if (request !== revision) return;
      update({ loading: false, error: folderError(error) });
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
    open: (start: string) => {
      update({ listing: undefined });
      return navigate(start);
    },
    close: () => {
      ++revision;
    },
    editPath: (path: string) => update({ path }),
    navigate,
    enterPath: () => {
      if (!looksAbsolute(state.path)) {
        ++revision;
        update({ loading: false, error: t("folders.absolute") });
        return Promise.resolve();
      }
      return navigate(state.path);
    },
    showHidden: (hidden: boolean) => navigate(state.listing?.path ?? state.path, hidden),
    choose: async (onChoose: FolderChoice, onClose: () => void) => {
      if (!state.listing || state.loading || state.choosing) return;
      const request = ++revision;
      update({ choosing: true, error: "" });
      try {
        const outcome = await onChoose(state.listing.path);
        if (request !== revision) return;
        update({ choosing: false });
        if (outcome && !outcome.accepted) {
          update({ error: outcome.message || t("folders.rejected") });
          return;
        }
        onClose();
      } catch (error) {
        if (request !== revision) return;
        update({ choosing: false, error: folderError(error) });
      }
    },
  };
}
