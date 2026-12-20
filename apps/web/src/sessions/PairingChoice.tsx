import { ComputerIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useId } from "react";
import styles from "../shared/Doodle.module.css";
import { DoodleBox } from "../shared/Doodle.tsx";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";

// Keep the reveal controls outside the button that starts pairing.
export function PairingChoice({
  name,
  tag,
  here,
  title,
  seed,
  compact,
  onChoose,
}: {
  name: string;
  tag?: string | undefined;
  here?: boolean | undefined;
  title: string | undefined;
  seed: number;
  compact?: boolean;
  onChoose: () => void;
}) {
  const masked = useMasking();
  const id = useId();
  const label = (
    <>
      <span id={id} className={`max-w-full truncate ${compact ? "text-sm" : "font-medium"}`}>
        <Masked value={name} />
        {tag && (
          <>
            {" · "}
            <Masked value={tag} />
          </>
        )}
      </span>
      {here && <span className="text-muted-foreground text-sm">{t("pair.here")}</span>}
    </>
  );
  return (
    <li
      className={`${styles.pop} flex flex-col items-center ${compact ? "w-32 gap-1" : "w-36 gap-2"}`}
    >
      <button
        type="button"
        title={masked ? undefined : title}
        aria-labelledby={masked ? id : undefined}
        className={`${styles.wiggles} flex w-full flex-col items-center rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50 ${compact ? "gap-1" : "gap-2"}`}
        onClick={onChoose}
      >
        <DoodleBox
          width={compact ? 128 : 144}
          height={compact ? 84 : 96}
          seed={seed}
          draw
          className={styles.wiggle}
        >
          <HugeiconsIcon icon={ComputerIcon} size={compact ? 28 : 32} strokeWidth={2} />
        </DoodleBox>
        {!masked && label}
      </button>
      {masked && label}
    </li>
  );
}
