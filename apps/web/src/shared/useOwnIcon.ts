import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import { useIsMobile } from "@/hooks/use-mobile";
import { browserOS } from "../node/browserOS.ts";
import { nodeIcon } from "./nodeIcon.ts";

// useOwnIcon is what this device draws on its own critter's cap: its
// system's logo, or a phone or a computer by the screen where the system
// is not known.
export function useOwnIcon(): ReturnType<typeof nodeIcon> {
  const phone = useIsMobile();
  const platform = (navigator as { userAgentData?: { platform?: string } }).userAgentData?.platform;
  return nodeIcon(
    browserOS(platform, navigator.userAgent),
    phone ? SmartPhone01Icon : ComputerIcon,
  );
}
