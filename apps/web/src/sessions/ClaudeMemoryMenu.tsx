import {
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@/components/ui/dropdown-menu";
import { useMessages } from "../shared/useMessages.ts";

export function ClaudeMemoryMenu({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const t = useMessages();
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>{t("session.advanced")}</DropdownMenuSubTrigger>
      <DropdownMenuSubContent sheetTitle={t("session.advanced")}>
        <DropdownMenuGroup>
          <DropdownMenuLabel>{t("session.autoMemory")}</DropdownMenuLabel>
          <DropdownMenuRadioGroup value={value || "default"} onValueChange={onChange}>
            {(["default", "on", "off"] as const).map((value) => (
              <DropdownMenuRadioItem key={value} value={value}>
                {t(`session.autoMemory.${value}`)}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}
