import type { Remote } from "@openvandra/keywire/state";
import { type AgentSignInChallenge, signInAgent } from "@vandra/app";
import { useEffect, useRef, useState } from "react";

export type SignInState =
  | { agent: string; challenge?: AgentSignInChallenge; problem?: string }
  | undefined;

// useAgentSignIn runs one agent's sign-in at a time, for this device
// alone: the page and code the Node relays, and why it did not sign in.
export function useAgentSignIn(client: Remote) {
  const [state, setState] = useState<SignInState>();
  const end = useRef<(() => void) | undefined>(undefined);
  useEffect(() => () => end.current?.(), []);
  const start = async (agent: string) => {
    end.current?.();
    let stopped = false;
    end.current = () => {
      stopped = true;
    };
    setState({ agent });
    try {
      const follow = await signInAgent(client, agent);
      if (stopped) return follow.end();
      end.current = () => {
        stopped = true;
        follow.end();
      };
      for (;;) {
        const e = await follow.next();
        if (stopped) return;
        if (!e) return setState(undefined);
        if (e.event.case === "challenge") setState({ agent, challenge: e.event.value });
        else if (e.event.case === "done")
          return setState(
            e.event.value.signedIn ? undefined : { agent, problem: e.event.value.problem },
          );
      }
    } catch (e) {
      if (!stopped) setState({ agent, problem: e instanceof Error ? e.message : String(e) });
    }
  };
  const cancel = () => {
    end.current?.();
    end.current = undefined;
    setState(undefined);
  };
  return { state, start, cancel };
}
