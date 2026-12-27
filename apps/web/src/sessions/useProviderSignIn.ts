import type { Remote } from "@openvandra/keywire/state";
import { type AgentSignInChallenge, type ProviderSignInFollow, signInProvider } from "@vandra/app";
import { useEffect, useRef, useState } from "react";

export type ProviderSignInState =
  | {
      provider: string;
      phase: "starting" | "challenge" | "submitting" | "failed";
      challenge?: AgentSignInChallenge;
      problem?: string;
      verificationUrl?: string;
    }
  | undefined;

// useProviderSignIn runs one local agent account's sign-in at a time, for
// this device alone. The authorization code is sent directly over the channel
// and never kept in state after submission.
export function useProviderSignIn(client: Remote | undefined) {
  const [state, setState] = useState<ProviderSignInState>();
  const end = useRef<(() => void) | undefined>(undefined);
  const followRef = useRef<ProviderSignInFollow | undefined>(undefined);
  useEffect(() => () => end.current?.(), []);

  const start = async (provider: string) => {
    if (!client) return;
    end.current?.();
    followRef.current = undefined;
    let stopped = false;
    end.current = () => {
      stopped = true;
    };
    setState({ provider, phase: "starting" });
    try {
      const follow = await signInProvider(client, provider);
      if (stopped) return follow.end();
      followRef.current = follow;
      end.current = () => {
        stopped = true;
        followRef.current = undefined;
        follow.end();
      };
      for (;;) {
        const e = await follow.next();
        if (stopped) return;
        if (!e) {
          followRef.current = undefined;
          return setState(undefined);
        }
        if (e.event.case === "challenge") {
          setState({ provider, phase: "challenge", challenge: e.event.value });
        } else if (e.event.case === "done") {
          followRef.current = undefined;
          return setState(
            e.event.value.signedIn
              ? undefined
              : {
                  provider,
                  phase: "failed",
                  problem: e.event.value.problem,
                  verificationUrl: e.event.value.verificationUrl,
                },
          );
        }
      }
    } catch {
      followRef.current = undefined;
      if (!stopped) {
        setState({
          provider,
          phase: "failed",
        });
      }
    }
  };

  const submit = async (code: string) => {
    const follow = followRef.current;
    const trimmed = code.trim();
    if (!follow || !trimmed) return;
    setState((cur) => (cur ? { ...cur, phase: "submitting" } : cur));
    try {
      await follow.reply(trimmed);
    } catch {
      setState((cur) =>
        cur
          ? {
              provider: cur.provider,
              phase: "failed",
            }
          : cur,
      );
    }
  };

  const cancel = () => {
    end.current?.();
    end.current = undefined;
    followRef.current = undefined;
    setState(undefined);
  };

  return { state, start, submit, cancel };
}
