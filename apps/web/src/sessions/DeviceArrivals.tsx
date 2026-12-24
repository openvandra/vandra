import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import type { Device } from "@vandra/app";
import styles from "../shared/Doodle.module.css";
import { brandPalette } from "../shared/Doodle.tsx";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { nodeIcon } from "../shared/nodeIcon.ts";
import { Critter } from "./Critter.tsx";

// DeviceArrivals is each device that joined while the code was shown,
// hopping in under its umbrella.
export function DeviceArrivals({ devices }: { devices: Device[] }) {
  return (
    <ul
      className={`${brandPalette} ${styles.scene} flex min-h-8 flex-wrap items-end justify-center gap-x-6 gap-y-4`}
      role="status"
    >
      {devices.map((device) => (
        <li key={device.key} className="flex w-24 flex-col items-center gap-1">
          <div className={styles.hop}>
            <Critter
              id={device.key}
              mood="happy"
              size={56}
              umbrella
              icon={nodeIcon(device.os, device.app ? ComputerIcon : SmartPhone01Icon)}
            />
          </div>
          <span className={`${styles.tick} max-w-full truncate font-semibold text-sm`}>
            <Masked value={device.name || t("devices.app")} />
          </span>
        </li>
      ))}
    </ul>
  );
}
