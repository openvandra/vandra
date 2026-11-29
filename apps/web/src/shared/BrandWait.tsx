import type { ReactNode } from "react";
import styles from "./BrandMark.module.css";
import { BrandMark } from "./BrandMark.tsx";
import { EmptyNote } from "./EmptyNote.tsx";
import { t } from "./messages.ts";
import { useConnectionPhase } from "./useWaitPhase.ts";
import type { WaitPhase } from "./waitPhase.ts";

// The slot never changes dimensions, including during the hidden delay and exit.
export function BrandWait({ phase, size = 48 }: { phase: WaitPhase; size?: number }) {
  const visible = ["wait", "open", "exiting"].includes(phase);
  return (
    <span
      className="inline-flex shrink-0 items-center justify-center"
      style={{ width: size, height: size }}
    >
      <span
        className={`${visible ? "visible" : "invisible"} ${phase === "exiting" ? styles.exit : ""}`}
      >
        <BrandMark
          size={size}
          state={
            phase === "wait" || phase === "exiting"
              ? "wait"
              : phase === "open" || phase === "reveal"
                ? "open"
                : "still"
          }
          paused={phase === "exiting"}
        />
      </span>
    </span>
  );
}

// Connection state is presentation only: it never changes the mirrored content.
export function ConnectionGate({
  state,
  children,
  failure,
  offline,
  synced = true,
}: {
  // "waiting" is a Node's Remote between links, as "disconnected" is.
  state: "connecting" | "connected" | "disconnected" | "waiting" | "closed";
  children: ReactNode;
  failure?: ReactNode;
  // offline is shown, rather than a wait, while what was never there is
  // known to be out of reach.
  offline?: ReactNode;
  synced?: boolean;
}) {
  const { phase, contentVisible } = useConnectionPhase(
    state === "connected" ? "success" : state === "closed" ? "failure" : "pending",
    synced,
  );
  if (phase === "failed" && failure) return <>{failure}</>;
  const blocked = !contentVisible;
  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <div
        className={`flex min-h-0 flex-1 flex-col ${blocked ? "invisible" : ""} ${phase === "reveal" ? styles.reveal : ""}`}
        inert={blocked}
      >
        {children}
      </div>
      {blocked && (
        <div
          className="absolute inset-0 flex items-center justify-center"
          role="status"
          aria-label={t(`connection.${state === "waiting" ? "disconnected" : state}`)}
        >
          {phase === "failed" ? (
            <EmptyNote label={t("connection.closed")} />
          ) : offline ? (
            offline
          ) : (
            <BrandWait phase={phase} size={32} />
          )}
        </div>
      )}
    </div>
  );
}
