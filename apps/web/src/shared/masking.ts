const key = "vandra.maskIdentifiers";

function read() {
  try {
    return localStorage.getItem(key) === "true";
  } catch {
    return false;
  }
}

// Each time masking starts it has a fresh identity. A reveal from an
// earlier period must not become visible again when masking is restarted.
export function maskingPreference() {
  let state = { enabled: read() };
  const listeners = new Set<() => void>();
  return {
    get: () => state,
    set(enabled: boolean) {
      if (state.enabled === enabled) return;
      state = { enabled };
      try {
        localStorage.setItem(key, String(enabled));
      } catch {
        // Keep the choice for this page if storage is unavailable.
      }
      for (const listener of listeners) listener();
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const masking = maskingPreference();
export const placeholder = "***";

// Keep home segments intact (a username can itself be an email). Each
// capturing split puts the hidden values at odd indices, even if repeated.
export function identifierParts(text: string) {
  let offset = 0;
  return text
    .split(/((?=[^\\/])(?<=(?:^|[\\/])(?:home|users)[\\/]+)[^\\/\r\n]+?(?=\s·\s|[\\/\r\n]|$))/gi)
    .flatMap((part, i) =>
      i % 2 ? [part] : part.split(/((?<![^\s@<>()[\],;])[^\s@<>()[\],;]+@[^\s@<>()[\],;]+)/g),
    )
    .map((text, i) => {
      const part = { text, offset, hidden: i % 2 === 1 };
      offset += text.length;
      return part;
    });
}

// Only for display labels. Raw paths still identify projects and files.
export function maskText(text: string): string {
  return identifierParts(text)
    .map((part) => (part.hidden ? placeholder : part.text))
    .join("");
}

export function maskFolder(name: string, path: string): string {
  // A shortened label can still start with the username, e.g. alex/src.
  const full = path
    .split(/[\\/]+/)
    .filter(Boolean)
    .join("/");
  if (
    full.endsWith(`/${name}`) &&
    /(?:^|\/)(?:home|users)$/i.test(full.slice(0, -name.length - 1))
  ) {
    return maskText(name.replace(/^[^/]+/, placeholder));
  }
  return maskText(name);
}

// Arbitrary output can be truncated, split across writes or contain images.
// Never infer that it is safe just because it lacks an email or path.
export function privateText(value: string, enabled = masking.get().enabled) {
  return enabled && value ? placeholder : value;
}

export function copyPrivateText(value: string) {
  return navigator.clipboard.writeText(privateText(value));
}

export function maskSelection(event: ClipboardEvent) {
  if (!masking.get().enabled) return;
  event.preventDefault();
  event.stopImmediatePropagation();
  event.clipboardData?.setData("text/plain", placeholder);
}
