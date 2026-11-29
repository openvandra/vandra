import { UserIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Guest } from "@vandra/app";
import { Chip } from "@/components/chip";
import { t } from "../shared/messages.ts";
import { GuestName } from "./GuestName.tsx";
import { shareHex } from "./sharing.ts";
export function GuestAttribution({ guest }: { guest: Guest | undefined }) {
  return guest ? (
    <Chip>
      <HugeiconsIcon icon={UserIcon} strokeWidth={2} />
      <GuestName
        name={guest.name || shareHex(guest.network).slice(0, 12) || t("share.guest")}
        anonymous={guest.anonymous}
      />
    </Chip>
  ) : null;
}
