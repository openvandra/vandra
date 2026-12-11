// The Node serves this page; once it serves a newer build, as after an
// update, the page loads it again when that loses nothing the user has
// typed or opened.

const checkEvery = 60_000;

// entryOf is the module script a page of this build loads, which names
// the build.
export function entryOf(html: string): string | undefined {
  return /<script\b[^>]*\btype="module"[^>]*\bsrc="([^"]+)"/.exec(html)?.[1];
}

// settled says whether the page holds nothing a reload would lose: no
// text typed and no dialog open.
function settled(root: ParentNode): boolean {
  if (root.querySelector('[role="dialog"], [role="alertdialog"]')) return false;
  for (const field of root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(
    "textarea, input",
  )) {
    if (field instanceof HTMLInputElement && !["text", "search", "url"].includes(field.type))
      continue;
    if (field.value !== "") return false;
  }
  for (const editable of root.querySelectorAll('[contenteditable="true"]')) {
    if ((editable.textContent ?? "").replace(/[\s\u200b\ufeff]/g, "") !== "") return false;
  }
  return true;
}

export interface UpdateHost {
  current: string;
  fetchPage(): Promise<string>;
  settled(): boolean;
  reload(): void;
}

// checker returns a check that reloads the page once the Node serves a
// build other than current and the page is settled.
export function checker(host: UpdateHost): () => Promise<void> {
  let newer = false;
  return async () => {
    if (!newer) {
      let entry: string | undefined;
      try {
        entry = entryOf(await host.fetchPage());
      } catch {
        return; // the Node may be restarting
      }
      newer = entry !== undefined && entry !== host.current;
    }
    if (newer && host.settled()) host.reload();
  };
}

export function followUpdates(): void {
  const current = document
    .querySelector<HTMLScriptElement>('script[type="module"][src]')
    ?.getAttribute("src");
  if (import.meta.env.DEV || !current || !location.protocol.startsWith("http")) return;
  const check = checker({
    current,
    fetchPage: async () => {
      const response = await fetch("/", { cache: "no-store" });
      if (!response.ok) throw new Error(`status ${response.status}`);
      return response.text();
    },
    settled: () => settled(document),
    reload: () => location.reload(),
  });
  setInterval(() => void check(), checkEvery);
  addEventListener("online", () => void check());
  // Only as the page comes into view: as it goes, as when it unloads, a
  // check would be cut off.
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void check();
  });
}
