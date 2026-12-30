import { formatInvite, type InviteLink, parseLink, parseTwin } from "@vandra/app";
import { lanLink, loopback, scannable } from "./devices.ts";

// The site's installers: its short links go to the latest release.
export const site = "https://vandra.live";
export const downloads = {
  mac: `${site}/download/mac`,
  windowsAmd64: `${site}/download/windows-amd64`,
  windowsArm64: `${site}/download/windows-arm64`,
};

// JoinWay is how a new machine reaches this Network, with the invite link
// it joins by that way: through one of its relays, on the local network,
// or, with neither, the link another device would open.
export type JoinWay =
  | { kind: "relay"; key: string; relay: string; link: string }
  | { kind: "lan"; key: string; link: string }
  | { kind: "site"; key: string; link: string };

function readInvite(link: string): InviteLink | undefined {
  try {
    const read = link.startsWith("vandra:") ? parseLink(link) : parseTwin(link).link;
    return read.kind === "invite" ? read.invite : undefined;
  } catch {
    return undefined;
  }
}

// joinWays are the ways links, an invite's, offer a new machine, the one
// to show by default first: a relay of relays the Node is connected to,
// in its order, then the local network. A relay's link is the Node's
// relayed invite pointed at that relay, as the Node is the same one there.
export function joinWays(
  links: string[],
  relays: readonly { url: string; connected: boolean }[],
): JoinWay[] {
  const ways: JoinWay[] = [];
  const relayed = links.map(readInvite).find((invite) => invite?.via);
  if (relayed) {
    const { at: _, ...invite } = relayed;
    for (const { url, connected } of relays)
      if (connected && !loopback(url))
        ways.push({
          kind: "relay",
          key: `relay ${url}`,
          relay: url,
          link: formatInvite({ ...invite, via: url }),
        });
  }
  const lan = lanLink(links);
  if (lan) ways.push({ kind: "lan", key: "lan", link: lan });
  const other = ways.length ? undefined : scannable(links);
  if (other) ways.push({ kind: "site", key: "site", link: other });
  return ways;
}

// shellQuoted is text as one word for a POSIX shell.
export const shellQuoted = (text: string): string => `'${text.replaceAll("'", `'\\''`)}'`;

// installCommand installs Vandra on a Linux machine, joins the network by
// link and runs the Node at login.
export const installCommand = (link: string): string =>
  `curl -fsSL ${site}/install.sh | sh -s -- ${shellQuoted(link)}`;
