import type { ReactNode } from "react";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
export function SharingChoice({
  disabled = false,
  label,
  value,
  choices,
  onChange,
}: {
  disabled?: boolean;
  label: string;
  value: string;
  choices: { value: string; label: string; content?: ReactNode }[];
  onChange: (value: string) => void;
}) {
  return (
    <Select
      disabled={disabled}
      items={choices}
      value={value}
      onValueChange={(v) => {
        if (v !== null) onChange(v);
      }}
    >
      <SelectTrigger className="w-full" aria-label={label}>
        <SelectValue>{choices.find((c) => c.value === value)?.content}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {choices.map((c) => (
          <SelectItem key={c.value} value={c.value}>
            {c.content ?? c.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
