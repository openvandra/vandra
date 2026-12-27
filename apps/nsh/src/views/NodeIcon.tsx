import { AndroidIcon, AppleIcon, WindowsNewIcon } from "@hugeicons/core-free-icons";
import { Icon } from "agentui/native";
import { Image } from "nsh";
import { tuxPath } from "../shared/tux-path.ts";

const logos = { apple: AppleIcon, android: AndroidIcon, windows: WindowsNewIcon };
const image = (path: string, filled = false) =>
  `data:image/svg+xml;utf8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="${filled ? "currentColor" : "none"}" stroke="${filled ? "none" : "currentColor"}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${path}</svg>`)}`;
const sources: Record<string, string> = {
  linux: image(`<path d="${tuxPath}"/>`, true),
  ...Object.fromEntries(
    Object.entries(logos).map(([name, paths]) => [
      name,
      image(paths.map(([, attrs]) => `<path d="${attrs.d}"/>`).join("")),
    ]),
  ),
};

export function NodeIcon(props: {
  os?: string | undefined;
  browser?: boolean;
  fallback?: "SmartPhone01" | "Browser" | "Computer";
  label?: string;
}) {
  const kind = () =>
    props.os === "macos" || props.os === "ios"
      ? "apple"
      : props.os === "windows"
        ? "windows"
        : props.os === "android"
          ? "android"
          : props.os === "linux"
            ? "linux"
            : undefined;
  return (
    <If
      when={kind()}
      else={
        <Icon
          name={props.fallback ?? (props.browser ? "Browser" : "Laptop")}
          tone="muted"
          label={props.label}
        />
      }
    >
      <Image
        src={sources[kind()!]}
        class="size-4 tint-muted-foreground shrink-0"
        accessible={!!props.label}
        accessibilityLabel={props.label}
      />
    </If>
  );
}
