import { type MessageKey, t } from "../shared/messages.ts";

// machineOS names a machine's system as its Node reports it: "macOS 26.1",
// "Windows 11 (26100)", or a Linux distribution by its own name.
export function machineOS(os: string | undefined, version = ""): string | undefined {
  if (os !== "macos" && os !== "linux" && os !== "windows") return undefined;
  const label = t(`machine.os.${os}` as MessageKey);
  if (!version) return label;
  return os === "linux" ? version : `${label} ${version}`;
}
