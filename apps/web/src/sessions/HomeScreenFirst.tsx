import { useState } from "react";
import { Button } from "@/components/ui/button";
import type { Phase } from "../node/setup.ts";
import styles from "../shared/Doodle.module.css";
import { brandPalette } from "../shared/Doodle.tsx";
import { t } from "../shared/messages.ts";
import { useOwnIcon } from "../shared/useOwnIcon.ts";
import { Critter } from "./Critter.tsx";

// HomeScreenFirst is an invite opened in an iOS browser, waiting to be
// added to the Home Screen and paired there, unless the person pairs this
// browser instead.
export function HomeScreenFirst({
  phase,
  onPhase,
}: {
  phase: Extract<Phase, { kind: "home-screen" }>;
  onPhase: (phase: Phase) => void;
}) {
  const icon = useOwnIcon();
  const [pairing, setPairing] = useState(false);
  async function pairHere() {
    setPairing(true);
    onPhase(await phase.pairHere());
  }
  return (
    <main
      className={`${brandPalette} ${styles.scene} flex min-h-dvh flex-col items-center justify-center bg-background px-4 py-8`}
    >
      <div className={`${styles.enter} flex max-w-sm flex-col items-center gap-6 text-center`}>
        <Critter id="here" mood="looking" size={88} icon={icon} />
        <div className="flex flex-col gap-2">
          <h1 className="font-semibold">{t("homeScreen.title")}</h1>
          <p className="text-muted-foreground text-sm">{t("homeScreen.how")}</p>
        </div>
        <Button variant="ghost" disabled={pairing} onClick={() => void pairHere()}>
          {t("homeScreen.here")}
        </Button>
      </div>
    </main>
  );
}
