import type { Command } from "@vandra/app";
import { useMemo, useState } from "react";
import { ComposerSuggestions } from "@/components/composer";
import { t } from "../shared/messages.ts";
import { commandSuggestions } from "./commands.ts";

// CommandSuggestions lists the commands that match what follows a "/" in
// the composer; choosing one puts it in the message.
export function CommandSuggestions({ commands }: { commands: Command[] }) {
  const [query, setQuery] = useState<string | null>(null);
  const suggestions = useMemo(() => commandSuggestions(commands, query ?? ""), [commands, query]);
  if (commands.length === 0) return null;
  return (
    <ComposerSuggestions
      trigger="/"
      {...suggestions}
      onQueryChange={setQuery}
      label={t("commands.label")}
      messages={{
        empty: t("commands.empty"),
        count: (n) => t(n === 1 ? "commands.one" : "commands.count", { n: String(n) }),
        of: (shown, n) => t("commands.of", { shown: String(shown), n: String(n) }),
      }}
      hints={[
        { keys: ["↑", "↓"], label: t("commands.keys.move") },
        { keys: ["↵"], label: t("commands.keys.insert") },
        { keys: ["esc"], label: t("commands.keys.close") },
      ]}
    />
  );
}
