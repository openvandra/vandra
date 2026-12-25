import { ComputerIcon } from "@hugeicons/core-free-icons";
import { CodeReadout } from "@/components/code-readout";
import { useIsMobile } from "@/hooks/use-mobile";
import styles from "../shared/Doodle.module.css";
import { DoodleBox, InkDots, Tie } from "../shared/Doodle.tsx";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { Critter } from "./Critter.tsx";

// JoinScene is a device asking to join: itself looking up, the code between,
// and the machine that lets it in under its umbrella. Once allowed, the
// dotted line between them is drawn through and this one's umbrella opens.
export function JoinScene({
  icon,
  label,
  peer,
  code,
  approved = false,
}: {
  icon: typeof ComputerIcon | "tux";
  label?: string | undefined;
  peer: { id: string; name?: string | undefined };
  code: string | undefined;
  approved?: boolean;
}) {
  // On a phone the three stay in one row, smaller, rather than wrapping
  // the machine under the code.
  const small = useIsMobile();
  const masked = useMasking();
  const critter = small ? 64 : 88;
  const box = small ? 160 : 200;
  const side = small ? "w-20" : "w-32";
  return (
    <div className="flex items-end justify-center gap-3 sm:gap-12" role="status">
      <div className={`flex ${side} shrink-0 flex-col items-center gap-2`}>
        <div className={styles.hop}>
          <div key={approved ? "allowed" : "asking"} className={approved ? styles.joy : ""}>
            <Critter
              id="here"
              mood={approved ? "happy" : "looking"}
              size={critter}
              umbrella={approved}
              icon={icon}
            />
          </div>
        </div>
        {label && <span className="font-semibold text-sm">{label}</span>}
      </div>
      <div className={`${label || peer.name ? "mb-12" : "mb-6"} flex flex-col items-center gap-2`}>
        <DoodleBox width={box} height={small ? 64 : 76} seed={9} draw boil={!!code && !approved}>
          {code && masked ? (
            <Masked value={code} />
          ) : code ? (
            <CodeReadout
              key={code}
              value={code}
              group={3}
              label={t("pairing.code")}
              className={styles.tick}
            />
          ) : (
            <InkDots />
          )}
        </DoodleBox>
        <Tie width={box} tied={approved} live />
      </div>
      <div className={`flex ${side} shrink-0 flex-col items-center gap-2`}>
        <div className={styles.hop} style={{ animationDelay: "120ms" }}>
          <Critter id={peer.id} mood="happy" size={critter} umbrella icon={ComputerIcon} />
        </div>
        {peer.name && (
          <span className="max-w-full truncate font-semibold text-sm">
            <Masked value={peer.name} />
          </span>
        )}
      </div>
    </div>
  );
}

export function AllowOn({ name }: { name: string }) {
  const [before, after] = t("first.allowOn", { name: "{name}" }).split("{name}");
  return (
    <>
      {before}
      <Masked value={name} />
      {after}
    </>
  );
}
