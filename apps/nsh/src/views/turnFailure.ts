import { type Session, SessionState, type Turn, TurnStatus, turnId } from "@vandra/app";

export function failedTurn(
  session: Session | undefined,
  records: readonly Turn[],
  epoch: Uint8Array | undefined,
) {
  if (
    !session ||
    session.retry ||
    session.state !== SessionState.IDLE ||
    !session.lastTurn ||
    (session.lastTurn.status !== TurnStatus.FAILED &&
      session.lastTurn.status !== TurnStatus.INTERRUPTED)
  )
    return undefined;
  const record =
    epoch &&
    records.find(
      (turn) =>
        turn.id === turnId(session.turns) &&
        !turn.rewound &&
        !turn.dismissed &&
        turn.epoch.length === epoch.length &&
        turn.epoch.every((byte, i) => byte === epoch[i]),
    );
  return { outcome: session.lastTurn, via: record?.via };
}
