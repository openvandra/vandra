import { isLanguage, type LanguagePreference } from "./language.ts";
import {
  type DefaultPermissionPreference,
  isDefaultPermissionPreference,
} from "./shared/defaultPermission.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export type PreferenceValues = {
  theme: ThemePreference;
  enterSends: boolean;
  pictureQuality: PictureQuality;
  language: LanguagePreference;
  followUp: FollowUpPreference;
  defaultPermission: DefaultPermissionPreference;
};

export type StoredPreferences = Partial<PreferenceValues>;
export type PreferencesState = "loading" | "saving" | "ready" | "error";

export function isFollowUpPreference(value: unknown): value is FollowUpPreference {
  return value === "queue" || value === "steer";
}

export function createPreferenceSaver(
  readCommitted: () => PreferenceValues,
  write: (values: PreferenceValues) => Promise<void>,
  commit: (values: PreferenceValues) => void,
  onPendingChange?: (pending: boolean) => void,
) {
  let active = false;
  let pendingPatch: Partial<PreferenceValues> | undefined;
  let pendingPromise: Promise<void> | undefined;
  let resolvePending: (() => void) | undefined;
  let rejectPending: ((cause: unknown) => void) | undefined;

  const flush = async () => {
    active = true;
    onPendingChange?.(true);
    try {
      while (pendingPatch) {
        const patch = pendingPatch;
        const resolve = resolvePending!;
        const reject = rejectPending!;
        pendingPatch = undefined;
        pendingPromise = undefined;
        resolvePending = undefined;
        rejectPending = undefined;
        const next: PreferenceValues = { ...readCommitted(), ...patch };
        try {
          await write(next);
          commit(next);
          resolve();
        } catch (cause) {
          reject(cause);
        }
      }
    } finally {
      active = false;
      onPendingChange?.(false);
    }
  };

  return (patch: Partial<PreferenceValues>): Promise<void> => {
    pendingPatch = { ...pendingPatch, ...patch };
    if (!pendingPromise) {
      pendingPromise = new Promise<void>((resolve, reject) => {
        resolvePending = resolve;
        rejectPending = reject;
      });
    }
    const result = pendingPromise;
    if (!active) void flush();
    return result;
  };
}

export function createPreferenceStore(options: {
  read: () => Promise<string | null | undefined>;
  write: (raw: string) => Promise<void>;
  readCommitted: () => PreferenceValues;
  commit: (values: PreferenceValues) => void;
  onStatusChange: (status: PreferencesState, error: string) => void;
}) {
  let loadStatus: "loading" | "ready" | "error" = "loading";
  let loadFailure: "none" | "read-error" | "corrupt" = "none";
  let loadError = "";
  let saving = false;
  let waitingForLoad = 0;
  let loadInFlight: Promise<void> | undefined;

  const emit = () => {
    if (loadStatus === "loading") {
      options.onStatusChange("loading", "");
    } else if (saving || waitingForLoad > 0) {
      options.onStatusChange("saving", "");
    } else if (loadStatus === "error") {
      options.onStatusChange("error", loadError);
    } else {
      options.onStatusChange("ready", "");
    }
  };

  const saver = createPreferenceSaver(
    options.readCommitted,
    (values) => options.write(JSON.stringify(values)),
    (values) => {
      options.commit(values);
      loadStatus = "ready";
      loadFailure = "none";
      loadError = "";
    },
    (pending) => {
      saving = pending;
      emit();
    },
  );

  const isReady = () => loadStatus === "ready";

  const load = (): Promise<void> => {
    if (isReady()) return Promise.resolve();
    if (loadInFlight) return loadInFlight;
    loadStatus = "loading";
    loadFailure = "none";
    loadError = "";
    emit();
    const run = (async () => {
      try {
        const raw = await options.read();
        if (!isReady()) {
          if (raw != null) {
            try {
              const parsed = parseStoredPreferencesStrict(raw);
              options.commit({ ...options.readCommitted(), ...parsed });
            } catch (parseCause) {
              const recovered = parseStoredPreferences(raw);
              if (Object.keys(recovered).length > 0) {
                options.commit({ ...options.readCommitted(), ...recovered });
              }
              loadStatus = "error";
              loadFailure = "corrupt";
              loadError = parseCause instanceof Error ? parseCause.message : String(parseCause);
              return;
            }
          }
          loadStatus = "ready";
          loadFailure = "none";
          loadError = "";
        }
      } catch (cause) {
        if (!isReady()) {
          loadStatus = "error";
          loadFailure = "read-error";
          loadError = cause instanceof Error ? cause.message : String(cause);
        }
      } finally {
        loadInFlight = undefined;
        emit();
      }
    })();
    loadInFlight = run;
    return run;
  };

  const update = (patch: Partial<PreferenceValues>): Promise<void> => {
    if (loadStatus === "ready") return saver(patch);
    waitingForLoad += 1;
    emit();
    return (async () => {
      let pendingSave: Promise<void> | undefined;
      try {
        await load();
        if (loadStatus === "error") {
          if (loadFailure !== "corrupt" || patch.defaultPermission === undefined) {
            throw new Error(loadError || "Could not load preferences.");
          }
        }
        pendingSave = saver(patch);
      } finally {
        waitingForLoad -= 1;
        emit();
      }
      await pendingSave;
    })();
  };

  return { load, update };
}

function parseStoredPreferencesStrict(raw: string): StoredPreferences {
  const value: unknown = JSON.parse(raw);
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("Stored preferences are invalid.");
  }
  const record = value as Record<string, unknown>;
  if (
    record.defaultPermission !== undefined &&
    !isDefaultPermissionPreference(record.defaultPermission)
  ) {
    throw new Error("Stored default permission is invalid.");
  }
  return parseStoredPreferences(raw);
}

export function parseStoredPreferences(raw: string): StoredPreferences {
  try {
    const value: unknown = JSON.parse(raw);
    if (!value || typeof value !== "object") return {};
    const record = value as Record<string, unknown>;
    const parsed: StoredPreferences = {};
    if (record.theme === "system" || record.theme === "light" || record.theme === "dark") {
      parsed.theme = record.theme;
    }
    if (isLanguage(record.language)) parsed.language = record.language;
    if (
      record.pictureQuality === "auto" ||
      record.pictureQuality === "save-data" ||
      record.pictureQuality === "sharp"
    ) {
      parsed.pictureQuality = record.pictureQuality;
    }
    if (typeof record.enterSends === "boolean") parsed.enterSends = record.enterSends;
    if (isFollowUpPreference(record.followUp)) parsed.followUp = record.followUp;
    if (isDefaultPermissionPreference(record.defaultPermission)) {
      parsed.defaultPermission = record.defaultPermission;
    }
    return parsed;
  } catch {
    return {};
  }
}
