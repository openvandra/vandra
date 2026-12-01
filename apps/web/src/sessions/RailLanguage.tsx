import { GlobeIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useSyncExternalStore } from "react";
import { AgentAppRailItem } from "@/components/agent-app/agent-app-rail";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { isLanguagePreference, languageOptions, languagePreference } from "../shared/language.ts";
import { useMessages } from "../shared/useMessages.ts";

export function RailLanguage() {
  const t = useMessages();
  const language = useSyncExternalStore(languagePreference.subscribe, languagePreference.get);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <AgentAppRailItem
            closeSidebarOnClick={false}
            icon={<HugeiconsIcon icon={GlobeIcon} strokeWidth={2} />}
            label={t("language.title")}
          />
        }
      />
      <DropdownMenuContent side="top" align="end">
        <DropdownMenuGroup>
          <DropdownMenuLabel>{t("language.title")}</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            aria-label={t("language.title")}
            value={language}
            onValueChange={(value) => {
              if (isLanguagePreference(value)) languagePreference.set(value);
            }}
          >
            <DropdownMenuRadioItem value="system">{t("language.system")}</DropdownMenuRadioItem>
            {languageOptions.map(({ value, label }) => (
              <DropdownMenuRadioItem key={value} value={value} lang={value}>
                {label}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
