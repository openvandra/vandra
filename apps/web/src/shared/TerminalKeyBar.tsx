import { useState } from "react";
import { Button } from "@/components/ui/button";
import { t } from "./messages.ts";
import { functionKeys, modifiers } from "./terminalKeys.ts";

const extra = [
  "Home",
  "End",
  "PgUp",
  "PgDn",
  "Ins",
  "Del",
  "Backspace",
  "Space",
  "Ctrl+C",
  "Ctrl+D",
  "Ctrl+L",
  "Ctrl+Z",
  ...functionKeys,
  "|",
  "~",
  "`",
  "\\",
  "_",
  "-",
];

export function TerminalKeyBar({
  pressed,
  toggle,
  send,
}: {
  pressed: number;
  toggle: (mask: number) => void;
  send: (key: string) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  function keyButton(key: string) {
    const mask = modifiers[key as keyof typeof modifiers];
    return (
      <Button
        key={key}
        variant={mask && pressed & mask ? "secondary" : "ghost"}
        size="sm"
        className="h-11 min-w-0 px-1 font-mono"
        aria-label={key === "Backspace" ? key : undefined}
        aria-pressed={mask ? Boolean(pressed & mask) : undefined}
        onClick={() => (mask ? toggle(mask) : send(key))}
      >
        {key === "Backspace" ? "⌫" : key}
      </Button>
    );
  }
  return (
    <div
      className="hidden max-h-1/2 shrink-0 overflow-y-auto overscroll-contain border-t bg-background px-1 pb-safe-or-1 max-sm:block pointer-coarse:block"
      onPointerDown={(event) => {
        if (event.target instanceof Element && event.target.closest("button"))
          event.preventDefault();
      }}
    >
      <div className="grid grid-cols-6">
        {["Esc", "Tab", "Ctrl", "Alt", "Shift"].map(keyButton)}
        <Button
          variant="ghost"
          size="sm"
          className="h-11 min-w-0 px-1"
          aria-label={t(expanded ? "queue.less" : "rail.more")}
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "−" : "…"}
        </Button>
      </div>
      <div className="grid grid-cols-5">{["←", "↓", "↑", "→", "Enter"].map(keyButton)}</div>
      {expanded && <div className="grid grid-cols-6 border-t">{extra.map(keyButton)}</div>}
    </div>
  );
}
