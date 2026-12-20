import { ComputerIcon, SmartPhone01Icon } from "@hugeicons/core-free-icons";
import type { Device, NodeIdentity } from "@vandra/app";
import { Button } from "@/components/ui/button";
import {
  Drawer,
  DrawerContent,
  DrawerFooter,
  DrawerHeader,
  DrawerTitle,
} from "@/components/ui/drawer";
import styles from "../shared/Doodle.module.css";
import { brandPalette, Tie } from "../shared/Doodle.tsx";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { nodeIcon } from "../shared/nodeIcon.ts";
import { Critter } from "./Critter.tsx";
import { dismissHandoffWelcome } from "./handoffWelcome.ts";

// HandoffWelcome is the sheet a phone just let in by a handoff sees once:
// itself under its umbrella, tied to the machine.
export function HandoffWelcome({
  device,
  machine,
}: {
  device: Device;
  machine: NodeIdentity | undefined;
}) {
  return (
    <Drawer open onOpenChange={(open) => !open && dismissHandoffWelcome()}>
      <DrawerContent>
        <div
          className={`${brandPalette} ${styles.scene} flex items-end justify-center gap-2 px-4 pt-16 pb-2`}
        >
          <div className="flex w-32 flex-col items-center gap-1">
            <div className={styles.hop}>
              <div className={styles.joy}>
                <Critter
                  id={device.key}
                  mood="happy"
                  size={64}
                  umbrella
                  icon={nodeIcon(device.os, SmartPhone01Icon)}
                />
              </div>
            </div>
            <span className="line-clamp-2 min-h-10 max-w-full text-balance break-words text-center font-medium text-sm">
              <Masked value={device.name} />
            </span>
          </div>
          <div className="mb-12">
            <Tie width={72} tied live={false} />
          </div>
          {machine && (
            <div className="flex w-32 flex-col items-center gap-1">
              <Critter
                id={machine.key}
                mood="happy"
                size={64}
                umbrella
                icon={nodeIcon(machine.os, ComputerIcon)}
              />
              <span className="line-clamp-2 min-h-10 max-w-full text-balance break-words text-center font-medium text-sm">
                <Masked value={machine.name} />
              </span>
            </div>
          )}
        </div>
        <DrawerHeader>
          <DrawerTitle>{t("handoff.welcome")}</DrawerTitle>
        </DrawerHeader>
        <DrawerFooter>
          <Button onClick={dismissHandoffWelcome}>{t("handoff.continue")}</Button>
        </DrawerFooter>
      </DrawerContent>
    </Drawer>
  );
}
