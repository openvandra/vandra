import { Moon02Icon, Sun03Icon, SunMoonIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useSyncExternalStore } from "react";
import { AgentAppRailItem } from "@/components/agent-app/agent-app-rail";
import { nextScheme } from "../shared/colorScheme.ts";
import { t } from "../shared/messages.ts";
import { colorScheme } from "../shared/theme.ts";

const icons = { system: SunMoonIcon, light: Sun03Icon, dark: Moon02Icon };

// SchemeToggle, at the foot of the rail for a mouse, steps through system,
// light and dark.
export function SchemeToggle() {
  const scheme = useSyncExternalStore(colorScheme.subscribe, () => colorScheme.scheme);
  const label = t(`scheme.${scheme}`);
  return (
    <AgentAppRailItem
      icon={<HugeiconsIcon icon={icons[scheme]} strokeWidth={2} />}
      label={label}
      onClick={() => colorScheme.set(nextScheme(scheme))}
    />
  );
}
