import {
  type Agent,
  AgentState,
  type Device,
  type Provider,
  ProviderKind,
  type Session,
  SessionState,
} from "@vandra/app";

export function ownModelUnavailable(
  agent: Pick<Agent, "ownOff"> | undefined,
  provider: string,
  session?: Pick<Session, "elsewhere" | "removed">,
): boolean {
  return !!agent?.ownOff && !provider && !session?.elsewhere && !session?.removed;
}

/**
 * Unified signed-out check for local-account agents: covers both the default
 * sign-in (empty provider id) and named AGENT_ACCOUNT providers.
 */
export function isAccountSignedOut(
  agent: Pick<Agent, "id" | "agentAccounts" | "state"> | undefined,
  providers: readonly Provider[],
  providerId: string,
): boolean {
  if (!agent?.agentAccounts) return false;
  if (!providerId) return agent.state === AgentState.SIGNED_OUT;
  const provider = providers.find(
    (p) => p.id === providerId && p.kind === ProviderKind.AGENT_ACCOUNT && p.agent === agent.id,
  );
  return provider?.state === AgentState.SIGNED_OUT;
}

export function isSessionAccountLocked(
  agent: Pick<Agent, "agentAccounts" | "agentAccountSwitch"> | undefined,
  session: Pick<Session, "native" | "turns" | "userSent" | "state"> | undefined,
  device?: Pick<Device, "temporary">,
): boolean {
  if (!agent?.agentAccounts || !session) return false;
  if (device?.temporary) return true;
  if (session.native !== "" || session.turns > 0n)
    return !agent.agentAccountSwitch || !device || session.state !== SessionState.IDLE;
  return (
    session.userSent === true ||
    session.state === SessionState.RUNNING ||
    session.state === SessionState.CANCELLING
  );
}

export function canSubmitSessionModelChange(
  agent: Pick<Agent, "agentAccounts" | "agentAccountSwitch"> | undefined,
  session: Pick<Session, "native" | "turns" | "userSent" | "state" | "provider"> | undefined,
  nextProvider: string,
  device?: Pick<Device, "temporary">,
): boolean {
  if (!isSessionAccountLocked(agent, session, device)) return true;
  return nextProvider === (session?.provider ?? "");
}

export function sessionAccountIssue(
  agent: Pick<Agent, "id" | "agentAccounts" | "state"> | undefined,
  providers: readonly Provider[],
  providerId: string,
  session?: Pick<Session, "elsewhere" | "removed">,
): "signedOut" | undefined {
  if (session?.elsewhere || session?.removed) return undefined;
  return isAccountSignedOut(agent, providers, providerId) ? "signedOut" : undefined;
}
