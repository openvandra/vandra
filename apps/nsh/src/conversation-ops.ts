import { signal } from "nsh";
import type { AccountSwitches } from "./client/account-switches.ts";
import { type Attached, HELD_FILE_BYTES, Upload } from "./client/files.ts";

export interface OpToken {
  readonly id: number;
  readonly scope: string;
}

export interface ScopedSignal<T> {
  (): T;
  set(value: T): void;
}

type UploadShown = { name: string; percent: number; upload: Upload };

/**
 * Isolates per-conversation async operation state (busy tokens, in-flight sends,
 * upload progress, compaction, and transient errors) while Conversation stays mounted
 * across session switches.
 */
export function conversationOps(
  currentScope: () => string,
  isDisposed: () => boolean,
  switches?: AccountSwitches,
) {
  const version = signal(0);
  const bump = () => version.set(version() + 1);

  let nextToken = 0;
  const tokensByScope = new Map<string, Set<number>>();
  const compactByScope = new Map<string, Set<number>>();
  const sendsByScope = new Map<string, number>();
  const activeSendQueue: string[] = [];
  const settledSendScopes: string[] = [];
  const errorsByScope = new Map<string, string>();
  const unattachedByScope = new Map<string, string>();
  const uploadsByScope = new Map<string, UploadShown>();

  const hasSend = (scope: string) => (sendsByScope.get(scope) ?? 0) > 0;
  const hasToken = (map: Map<string, Set<number>>, scope: string) =>
    (map.get(scope)?.size ?? 0) > 0;

  const isPending = (scope: string) => hasToken(tokensByScope, scope) || hasSend(scope);

  const removeFirst = (list: string[], value: string) => {
    const idx = list.indexOf(value);
    if (idx >= 0) list.splice(idx, 1);
  };

  const pending: ScopedSignal<boolean> = Object.assign(
    () => {
      version();
      return isPending(currentScope());
    },
    {
      set(busy: boolean) {
        if (busy) {
          const scope = currentScope();
          switches?.dismiss(scope);
          activeSendQueue.push(scope);
          sendsByScope.set(scope, (sendsByScope.get(scope) ?? 0) + 1);
          bump();
          return;
        }
        const current = currentScope();
        const fallback = hasSend(current) ? current : activeSendQueue[0];
        const target = settledSendScopes.shift() ?? fallback ?? current;
        removeFirst(activeSendQueue, target);
        const count = (sendsByScope.get(target) ?? 0) - 1;
        if (count <= 0) sendsByScope.delete(target);
        else sendsByScope.set(target, count);
        bump();
      },
    },
  );

  const error: ScopedSignal<string> = Object.assign(
    () => {
      version();
      const scope = currentScope();
      return switches?.error(scope) ?? errorsByScope.get(scope) ?? "";
    },
    {
      set(message: string) {
        const current = currentScope();
        if (!message) {
          switches?.dismiss(current);
          if (errorsByScope.delete(current)) bump();
          return;
        }
        // When a background send on another session just settled or failed before
        // upload started, never leak its error into the currently viewed session.
        const settling = settledSendScopes[0];
        if (settling && settling !== current) return;
        if (!settling && activeSendQueue.length > 0 && !hasSend(current)) return;
        errorsByScope.set(current, message);
        bump();
      },
    },
  );

  const unattached: ScopedSignal<string> = Object.assign(
    () => {
      version();
      return unattachedByScope.get(currentScope()) ?? "";
    },
    {
      set(message: string) {
        const current = currentScope();
        if (!message) {
          if (unattachedByScope.delete(current)) bump();
          return;
        }
        unattachedByScope.set(current, message);
        bump();
      },
    },
  );

  const begin = (scope = currentScope()): OpToken => {
    const id = ++nextToken;
    let set = tokensByScope.get(scope);
    if (!set) {
      set = new Set();
      tokensByScope.set(scope, set);
    }
    set.add(id);
    switches?.dismiss(scope);
    errorsByScope.delete(scope);
    bump();
    return { id, scope };
  };

  const end = (token: OpToken) => {
    const set = tokensByScope.get(token.scope);
    if (!set) return;
    if (!set.delete(token.id)) return;
    if (set.size === 0) tokensByScope.delete(token.scope);
    bump();
  };

  const beginCompact = (scope = currentScope()): OpToken => {
    const id = ++nextToken;
    let set = compactByScope.get(scope);
    if (!set) {
      set = new Set();
      compactByScope.set(scope, set);
    }
    set.add(id);
    switches?.dismiss(scope);
    errorsByScope.delete(scope);
    bump();
    return { id, scope };
  };

  const endCompact = (token: OpToken) => {
    const set = compactByScope.get(token.scope);
    if (!set) return;
    if (!set.delete(token.id)) return;
    if (set.size === 0) compactByScope.delete(token.scope);
    bump();
  };

  const compacting = () => {
    version();
    return hasToken(compactByScope, currentScope());
  };

  const setErrorFor = (scope: string, message: string) => {
    if (isDisposed() || currentScope() !== scope) return;
    if (!message) errorsByScope.delete(scope);
    else errorsByScope.set(scope, message);
    bump();
  };

  const setUnattachedFor = (scope: string, message: string) => {
    if (isDisposed() || currentScope() !== scope) return;
    if (!message) unattachedByScope.delete(scope);
    else unattachedByScope.set(scope, message);
    bump();
  };

  const clearTransient = (scope: string) => {
    const hadErr = errorsByScope.delete(scope);
    const hadUnattached = unattachedByScope.delete(scope);
    if (hadErr || hadUnattached) bump();
  };

  const uploading = {
    shown: () => {
      version();
      return uploadsByScope.get(currentScope());
    },
    start(files: readonly Attached[], originScope = currentScope()) {
      const large = files.some((file) => file.size > HELD_FILE_BYTES);
      const upload: Upload = new Upload((name, share) => {
        if (!large || isDisposed()) return;
        const percent = Math.floor(share * 100);
        const now = uploadsByScope.get(originScope);
        if (now?.upload !== upload || now.name !== name || now.percent !== percent) {
          uploadsByScope.set(originScope, { name, percent, upload });
          bump();
        }
      });
      return {
        upload,
        done: () => {
          if (hasSend(originScope)) settledSendScopes.push(originScope);
          if (uploadsByScope.get(originScope)?.upload === upload) {
            uploadsByScope.delete(originScope);
            bump();
          }
        },
      };
    },
  };

  return {
    pending,
    error,
    unattached,
    compacting,
    uploading,
    begin,
    end,
    beginCompact,
    endCompact,
    setErrorFor,
    setUnattachedFor,
    clearTransient,
  };
}
