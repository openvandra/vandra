import { useState, useSyncExternalStore } from "react";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { familyName, terminalFont, terminalSizes } from "../shared/terminalFont.ts";
import { useMessages } from "../shared/useMessages.ts";

// TerminalFontFields are the font and size this device shows terminals
// in; open terminals take a change at once.
export function TerminalFontFields() {
  const t = useMessages();
  const font = useSyncExternalStore(terminalFont.subscribe, terminalFont.get);
  const [typed, setTyped] = useState<string>();
  // A name is taken once typed, not at each letter.
  const take = () => {
    if (typed !== undefined) terminalFont.set({ ...font, family: familyName(typed) });
    setTyped(undefined);
  };
  const sizes = [
    { value: "default", label: t("terminal.defaultSize") },
    ...terminalSizes.map((s) => ({ value: String(s), label: String(s) })),
  ];
  return (
    <>
      <Field orientation="responsive">
        <FieldLabel htmlFor="settings-terminal-font">{t("terminal.font")}</FieldLabel>
        <Input
          id="settings-terminal-font"
          value={typed ?? font.family}
          placeholder={t("terminal.defaultFont")}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setTyped(e.target.value)}
          onBlur={take}
          onKeyDown={(e) => {
            if (e.key === "Enter") take();
          }}
        />
      </Field>
      <Field orientation="responsive">
        <FieldLabel id="settings-terminal-size-label" htmlFor="settings-terminal-size">
          {t("terminal.size")}
        </FieldLabel>
        <Select
          items={sizes}
          value={font.size === undefined ? "default" : String(font.size)}
          onValueChange={(value) => {
            if (value) terminalFont.set({ ...font, size: Number(value) || undefined });
          }}
        >
          <SelectTrigger
            id="settings-terminal-size"
            aria-labelledby="settings-terminal-size-label"
            className="w-full"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {sizes.map(({ value, label }) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
    </>
  );
}
