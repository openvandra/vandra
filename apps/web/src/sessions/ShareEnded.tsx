import { Empty, EmptyDescription, EmptyHeader } from "@/components/ui/empty";
import styles from "../shared/Doodle.module.css";
import { brandPalette } from "../shared/Doodle.tsx";
import { t } from "../shared/messages.ts";
import { useOwnIcon } from "../shared/useOwnIcon.ts";
import { OutInTheRain } from "./Weather.tsx";

// ShareEnded is a guest whose share was closed: back out in the rain.
export function ShareEnded() {
  return (
    <Empty className={`${brandPalette} ${styles.scene}`}>
      <EmptyHeader className={styles.enter}>
        <OutInTheRain icon={useOwnIcon()} size={64} />
        <EmptyDescription role="status">{t("guest.ended")}</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}
