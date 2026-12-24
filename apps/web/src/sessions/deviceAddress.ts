// opensOnThisDevice says whether a web address names whichever machine
// opens it: a frame or a tab here reaches this device, not the Node
// the agent that gave it runs on. URL has already written the host's
// other spellings (127.1, 2130706433, [::ffff:127.0.0.1]) in these forms.
export function opensOnThisDevice(address: string): boolean {
  let url: URL;
  try {
    url = new URL(address);
  } catch {
    return false;
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return false;
  const host = url.hostname.toLowerCase().replace(/\.$/, "");
  return (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    /^127\.\d+\.\d+\.\d+$/.test(host) ||
    host === "[::1]" ||
    // Listening on every address: browsers reach this device there.
    host === "0.0.0.0" ||
    host === "[::]" ||
    // IPv4-mapped forms of the above.
    host === "[::ffff:0:0]" ||
    /^\[::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}\]$/.test(host)
  );
}

// asksBeforeFraming says whether to ask before showing address in a
// frame here: not where this device is the Node's own machine.
export const asksBeforeFraming = (address: string, onNodeMachine: boolean) =>
  !onNodeMachine && opensOnThisDevice(address);
