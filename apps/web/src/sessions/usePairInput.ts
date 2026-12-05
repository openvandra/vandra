import { WEB_APP } from "@vandra/app";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  type Address,
  blocked,
  meaning,
  onLocalNetwork,
  readAddress,
  socketOf,
  startAddress,
} from "../node/address.ts";
import { nodeURL } from "../node/device.ts";
import { accessNow, localNetwork } from "../node/localAccess.ts";
import {
  askRelay,
  findReach,
  type NearbyNode,
  nodePort,
  probeNode,
  reachesLocal,
} from "../node/nearby.ts";
import type { OIDCTarget } from "../node/oidc.ts";
import { readPairInput } from "../node/pairInput.ts";
import { shellPairing } from "../shared/shell.ts";

// PairInputState is where what was typed stands: not tried yet, under
// way, or what trying it found where it found nothing to go on with.
export type PairInputState =
  | { kind: "idle" }
  | { kind: "trying" }
  | { kind: "permission" }
  | { kind: "bad" }
  | { kind: "oidc"; target: OIDCTarget }
  | { kind: "noRelay" }
  | { kind: "noCode" }
  | { kind: "none"; host: string }
  | { kind: "blocked"; page: string; denied?: true }
  | { kind: "inviteOnly"; host: string };

// tryFor bounds how long an address is waited on; askFor, how long the
// browser asking the person whether the page may reach it.
const tryFor = 8000;
const askFor = 120_000;

// usePairInput is what a person typed to pair by, nothing of it stored. A
// link is opened as the page opens one; a code is looked up at relay; at
// an address, a relay's Nodes are looked up there, a Node elsewhere is
// gone to, to pair from its own page, but knocked on from here in the
// phone app, and this page's own Node is knocked on here. A Node on the local network this https page may not open is
// knocked on directly where the browser lets the page dial it, as Chrome
// does once the person allows it; else it is offered to open. The page's
// own address, but the official web app's, is tried
// once as it opens, quietly.
export function usePairInput({
  relay,
  onRelay,
  onNode,
  onFound,
}: {
  relay: string | undefined;
  onRelay: (relay: string) => void;
  // onNode is this page's own Node, to list; onFound one a code found, to
  // knock on.
  onNode: (node: NearbyNode) => void;
  onFound: (node: NearbyNode) => void;
}) {
  const [typed, setTyped] = useState("");
  const [state, setState] = useState<PairInputState>({ kind: "idle" });
  const [ownOIDC, setOwnOIDC] = useState<OIDCTarget>();
  const latest = useRef(0);
  // dial asks a Node on the local network for itself directly, and knocks
  // on it: done, or the turn has passed; denied, where the browser does
  // not let the page; none, where nothing answered so.
  const dial = useCallback(
    async (at: Address, turn: number): Promise<"done" | "denied" | "none"> => {
      const access = await accessNow(navigator.permissions, localNetwork);
      if (turn !== latest.current) return "done";
      if (access === "unknown") return "none";
      if (access === "denied") return "denied";
      // Dialling is what makes the browser ask the person.
      if (access === "prompt") setState({ kind: "permission" });
      const probe = await probeNode(
        at.page,
        AbortSignal.timeout(access === "prompt" ? askFor : tryFor),
      );
      if (turn !== latest.current) return "done";
      setState({ kind: "trying" });
      if (probe?.node) {
        setState({ kind: "idle" });
        onFound({ ...probe.node, url: socketOf(at.page) });
        return "done";
      }
      return (await accessNow(navigator.permissions, localNetwork)) === "denied"
        ? "denied"
        : "none";
    },
    [onFound],
  );
  const tryAddress = useCallback(
    async (address: Address, quiet: boolean) => {
      const turn = ++latest.current;
      if (!quiet) setState({ kind: "trying" });
      // Each place the address may mean is tried in turn; those this page
      // may not ask are offered to open, where no other answered.
      const offered: Address[] = [];
      let denied = false;
      for (let at: Address | undefined = address; at; at = at.next) {
        if (blocked(location.protocol, at, reachesLocal(location, navigator.userAgent))) {
          const direct = onLocalNetwork(at.page) ? await dial(at, turn) : "none";
          if (direct === "done") return;
          denied ||= direct === "denied";
          offered.push(at);
          continue;
        }
        const signal = AbortSignal.timeout(tryFor);
        const [answer, node] = await Promise.all([
          askRelay(at.relay, signal),
          probeNode(at.page, signal),
        ]);
        const site = new URL(at.page);
        const other = site.origin !== location.origin;
        const oidc =
          node?.oidc && site.protocol === "https:" && !shellPairing()
            ? { origin: site.origin, providers: node.oidc }
            : undefined;
        if (!other) setOwnOIDC(oidc);
        if (turn !== latest.current) return;
        if (!quiet && other && oidc) return setState({ kind: "oidc", target: oidc });
        const found = meaning(answer, node);
        if (found === "relay" || found === "refused") {
          setState({ kind: "idle" });
          return onRelay(at.relay);
        }
        if (found === "node") {
          // The phone app keeps its device at its own page, which going
          // to the Node's would leave: it knocks from here instead.
          if (other && shellPairing() && node?.node) {
            setState({ kind: "idle" });
            return onFound({ ...node.node, url: socketOf(at.page) });
          }
          if (other) return location.assign(at.page);
          if (node?.node) {
            setState({ kind: "idle" });
            return onNode({ ...node.node, url: nodeURL() });
          }
          return setState({ kind: "inviteOnly", host: at.host });
        }
      }
      // Of the places it may not ask, a Node's port is likeliest.
      const open = offered.find((a) => new URL(a.page).port === String(nodePort)) ?? offered[0];
      if (open) return setState({ kind: "blocked", page: open.page, ...(denied && { denied }) });
      setState(quiet ? { kind: "idle" } : { kind: "none", host: address.host });
    },
    [onRelay, onNode, onFound, dial],
  );
  const submit = async () => {
    const input = readPairInput(typed);
    if (!input) return setState({ kind: "bad" });
    if (input.kind === "link") {
      // The page reads a link as it opens.
      location.hash = input.hash;
      return location.reload();
    }
    if (input.kind === "address") return tryAddress(input.address, false);
    if (!relay) return setState({ kind: "noRelay" });
    const turn = ++latest.current;
    setState({ kind: "trying" });
    const node = await findReach(input.code, relay);
    if (turn !== latest.current) return;
    setState(node ? { kind: "idle" } : { kind: "noCode" });
    if (node) onFound(node);
  };
  // biome-ignore lint/correctness/useExhaustiveDependencies: tried once, as the page opens.
  useEffect(() => {
    const own = readAddress(startAddress(location.origin, WEB_APP));
    if (own) void tryAddress(own, true);
  }, []);
  return {
    typed,
    state,
    ownOIDC,
    setTyped: (value: string) => {
      setTyped(value);
      if (state.kind !== "trying") setState({ kind: "idle" });
    },
    submit: () => void submit(),
  };
}

export type PairInputControl = ReturnType<typeof usePairInput>;
