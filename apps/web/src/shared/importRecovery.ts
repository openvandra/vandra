const key = "vandra:import-reload";
const windowMs = 60_000;

export function isImportFailure(error: unknown): boolean {
  return (
    error instanceof Error &&
    /Importing a module script failed|Failed to fetch dynamically imported module|error loading dynamically imported module/i.test(
      error.message,
    )
  );
}

// Persist before navigating: several rejected chunks can arrive together,
// and a missing chunk may still be missing in the replacement document.
export function importRecovery(
  storage: Pick<Storage, "getItem" | "setItem">,
  reload: () => Promise<boolean>,
  now = Date.now,
) {
  let reloading = false;
  return () => {
    if (reloading) return true;
    try {
      const previous = Number(storage.getItem(key));
      const time = now();
      if (previous > 0 && time - previous < windowMs) return false;
      storage.setItem(key, String(time));
    } catch {
      // Without persistence a reload cannot be bounded across documents.
      return false;
    }
    reloading = true;
    void reload().then(
      (navigated) => {
        if (!navigated) reloading = false;
      },
      () => {
        reloading = false;
      },
    );
    return true;
  };
}

export function recoverImport(): boolean {
  return recover();
}

export async function reloadReachablePage(
  page: string,
  reload: () => void,
  request: typeof fetch = fetch,
): Promise<boolean> {
  const at = new URL(page);
  at.hash = "";
  try {
    const response = await request(at.href, {
      method: "HEAD",
      cache: "no-store",
      signal: AbortSignal.timeout(5000),
    });
    if (!response.ok) return false;
  } catch {
    // A relay connection does not make the page's HTTP origin reachable.
    // Keep the loaded document instead of replacing it with a failed load.
    return false;
  }
  reload();
  return true;
}

const recover = importRecovery(
  {
    getItem: (key) => sessionStorage.getItem(key),
    setItem: (key, value) => sessionStorage.setItem(key, value),
  },
  () => reloadReachablePage(location.href, () => location.reload()),
);
