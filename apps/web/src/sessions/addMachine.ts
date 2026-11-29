import { scannable } from "./devices.ts";

// The site's installers: its short links go to the latest release.
export const site = "https://vandra.live";
export const downloads = {
  mac: `${site}/download/mac`,
  windowsAmd64: `${site}/download/windows-amd64`,
  windowsArm64: `${site}/download/windows-arm64`,
};

// joinLink is the invite link another machine joins by: one it can reach,
// not this machine's loopback.
export const joinLink = (links: string[]): string | undefined => scannable(links);

// shellQuoted is text as one word for a POSIX shell.
export const shellQuoted = (text: string): string => `'${text.replaceAll("'", `'\\''`)}'`;

// installCommand installs Vandra on a Linux machine, joins the network by
// link and runs the Node at login.
export const installCommand = (link: string): string =>
  `curl -fsSL ${site}/install.sh | sh -s -- ${shellQuoted(link)}`;
