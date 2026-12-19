import { ComputerIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useCallback, useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { nodeURL } from "../node/device.ts";
import { readLink } from "../node/invite.ts";
import { findHere, type LocalAccess, localAccess } from "../node/localAccess.ts";
import {
  askRelay,
  fetchLocal,
  localNode,
  type NearbyNode,
  nearbyChoices,
  parseFound,
  type RelayAnswer,
  reachesLocal,
} from "../node/nearby.ts";
import { pageRelay } from "../node/pageRelay.ts";
import { BrandWait } from "../shared/BrandWait.tsx";
import styles from "../shared/Doodle.module.css";
import { brandPalette, DoodleBox, DrawnMark } from "../shared/Doodle.tsx";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { shellDiscovery, shellPairing } from "../shared/shell.ts";
import { useMessages } from "../shared/useMessages.ts";
import { useOwnIcon } from "../shared/useOwnIcon.ts";
import { useWaitPhase } from "../shared/useWaitPhase.ts";
import { AppUpdate } from "./AppUpdateSettings.tsx";
import { site } from "./addMachine.ts";
import { Manuals } from "./Manuals.tsx";
import { OIDCPairing } from "./OIDCPairing.tsx";
import { PairField } from "./PairField.tsx";
import { type Knock, PasswordEntry } from "./PasswordEntry.tsx";
import { usePairInput } from "./usePairInput.ts";
import { OutInTheRain } from "./Weather.tsx";

// Unpaired is a browser that has joined nothing yet: under the drawn mark,
// or out in the rain when its pairing failed or was turned away. It takes
// one thing to pair by, a link, a Node's code or an address, and lists
// the Nodes it finds: this computer's and those it hears on the local
// network, asked at once where the browser lets the page reach them; one
// a link named, knocked on only once chosen; those a relay has from this
// browser's network; and, in the Android app, those the app finds. One that takes a password asks for it, at
// once where it is the only one. In the iOS or Android app it also scans
// a Node's code.
// A link it was opened with that is no invite is for the app, or a paired
// device, to follow: it says why it cannot, and in a browser offers the
// app.
export function Unpaired({
  error,
  refused,
  link,
  pairedBy,
  offered,
  onKnock,
}: {
  error?: string | undefined;
  refused?: boolean | undefined;
  link?: string | undefined;
  // pairedBy is the relay a pairing that failed went by.
  pairedBy?: string | undefined;
  // offered is the Node a link named, to knock on once chosen.
  offered?: NearbyNode | undefined;
  onKnock: Knock;
}) {
  const t = useMessages();
  const icon = useOwnIcon();
  const pair = shellPairing();
  const read = link === undefined ? undefined : readLink(link);
  // The one relay it looks Nodes up at: one given on the page, or else
  // one a relay link names, the one a pairing went by, or its build's.
  const linked = read?.kind === "relay" ? read.relay : undefined;
  // A relay given stands until another link is opened.
  const [given, setGiven] = useState<{ relay: string; over: string | undefined }>();
  const give = useCallback((relay: string) => setGiven({ relay, over: linked }), [linked]);
  // A Node this page's address said it is, to knock on here.
  const [addressed, setAddressed] = useState<NearbyNode>();
  const relay =
    (given && given.over === linked ? given.relay : undefined) ?? linked ?? pairedBy ?? pageRelay;
  const answer = useRelay(relay);
  const relayed = answer?.kind === "nearby" ? answer.nodes : [];
  const { found, searching } = useFound();
  const access = useLocalAccess(!pair);
  const own = location.host === localNode;
  // Until the browser says, nothing is offered.
  const finding =
    pair || (!own && !access)
      ? "none"
      : findHere(own, reachesLocal(location, navigator.userAgent), access ?? "unknown");
  // Asked for by the person, where the browser would first ask them.
  const [asked, setAsked] = useState(false);
  const local = useLocal(finding === "ask" || (finding === "offer" && asked));
  const [chosen, setChosen] = useState<NearbyNode>();
  // starting is the New Network popover open.
  const [starting, setStarting] = useState(false);
  // A Node elsewhere on the local network is knocked on from its own page.
  const knock = (node: NearbyNode) =>
    node.link ? location.assign(node.link) : node.password ? setChosen(node) : void onKnock(node);
  const input = usePairInput({ relay, onRelay: give, onNode: setAddressed, onFound: knock });
  const nearby = [
    ...(addressed ? [addressed] : []),
    ...local.nodes,
    ...(offered ? [offered] : []),
    ...found,
    ...relayed,
  ].filter((n, i, all) => all.findIndex((m) => sameKey(m, n)) === i);
  const choices = nearbyChoices(nearby);
  const only = choices.length === 1 && choices[0]!.node.password ? choices[0]!.node : undefined;
  const oidc = input.state.kind === "oidc" ? input.state.target : undefined;
  const masked = useMasking();
  const entering = chosen ?? (!error && !refused && !oidc ? only : undefined);
  const lookingPhase = useWaitPhase(choices.length ? "idle" : "pending");
  if (entering)
    return (
      <PasswordEntry
        node={entering}
        oidc={entering.url === nodeURL() ? input.ownOIDC : undefined}
        onKnock={onKnock}
        onBack={chosen && choices.length > 1 ? () => setChosen(undefined) : undefined}
      />
    );
  const linkError =
    link === undefined
      ? undefined
      : read?.kind === "unsupported"
        ? t("link.newer")
        : read
          ? undefined
          : t("link.invalid");
  const rain = error || refused || linkError;

  // Where Nodes are looked for at all: by the app, or through a relay.
  const looks = searching || answer?.kind === "nearby";
  const listed = choices.length > 0;
  const openInApp = link !== undefined && read && !pair;
  const middle = listed || looks || openInApp;
  // On the web starting a Network only means getting Vandra: it stands
  // beside joining on a wide page while nothing is found, and otherwise
  // waits behind a quiet link.
  const two = !listed;
  return (
    <main
      className={`${brandPalette} ${styles.scene} @container h-dvh overflow-y-auto bg-background`}
    >
      <div className="flex min-h-full flex-col items-center justify-center gap-12 px-6 py-12">
        <div className={`${styles.enter} flex flex-col items-center gap-4`}>
          {rain ? (
            <>
              <OutInTheRain icon={icon} />
              <p role="status" className="max-w-sm text-center">
                {privateText(
                  linkError ?? (error ? t("pair.failed", { error }) : t("pair.notApproved")),
                  masked,
                )}
              </p>
              {read?.kind === "unsupported" && <AppUpdate />}
            </>
          ) : (
            <>
              <DrawnMark size={128} drawn />
              <span
                role="img"
                aria-label={t("app.title")}
                className={styles.tick}
                style={{ animationDelay: "550ms" }}
              >
                <img src="/wordmark-warm-black.svg" alt="" className="h-10 dark:hidden" />
                <img src="/wordmark-reversed.svg" alt="" className="hidden h-10 dark:block" />
              </span>
            </>
          )}
        </div>
        <div
          className={`flex w-full max-w-sm flex-col gap-8 ${two ? "@3xl:grid @3xl:max-w-column @3xl:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] @3xl:items-start @3xl:gap-x-12 @3xl:gap-y-6" : ""}`}
        >
          <div className={`flex w-full flex-col items-center gap-6 ${two ? "@3xl:contents" : ""}`}>
            {two && (
              <h2 className="hidden text-center font-medium @3xl:col-start-1 @3xl:row-start-1 @3xl:block">
                {t("pair.join")}
              </h2>
            )}
            {middle && (
              <div className="flex flex-col items-center gap-6 @3xl:col-start-1 @3xl:row-start-2">
                {choices.length ? (
                  // One for each Node: knocking on it joins its Network.
                  <ul className="flex flex-wrap justify-center gap-4">
                    {choices.map(({ node, label }, i) => (
                      <li key={hex(node.key)} className={styles.pop}>
                        <button
                          type="button"
                          title={node.networkName}
                          className={`${styles.wiggles} flex w-36 flex-col items-center gap-2 rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50`}
                          onClick={() => knock(node)}
                        >
                          <DoodleBox
                            width={144}
                            height={96}
                            seed={i + 7}
                            draw
                            className={styles.wiggle}
                          >
                            <HugeiconsIcon icon={ComputerIcon} size={32} strokeWidth={2} />
                          </DoodleBox>
                          <span className="max-w-full truncate font-medium">{label}</span>
                          {node.here && (
                            <span className="text-muted-foreground text-sm">{t("pair.here")}</span>
                          )}
                        </button>
                      </li>
                    ))}
                  </ul>
                ) : (
                  looks && (
                    <div
                      className="flex items-center gap-2 text-muted-foreground text-sm"
                      role="status"
                    >
                      <BrandWait phase={lookingPhase} size={24} />
                      {t("first.looking")}
                    </div>
                  )
                )}
                {openInApp && (
                  <Button variant="outline" render={<a href={link} />}>
                    {t("link.openInApp")}
                  </Button>
                )}
              </div>
            )}
            <div
              className={`w-full @3xl:col-start-1 ${middle ? "@3xl:row-start-3" : "@3xl:row-start-2"}`}
            >
              <PairField
                input={input}
                onScan={pair && (() => pair("scan"))}
                onFind={finding === "offer" && !asked ? () => setAsked(true) : undefined}
                finding={finding === "offer" && asked && !local.answered}
              />
            </div>
            <div
              className={`flex flex-col items-center gap-6 text-center empty:hidden @3xl:col-start-1 ${middle ? "@3xl:row-start-4" : "@3xl:row-start-3"}`}
            >
              <OIDCPairing target={oidc ?? input.ownOIDC} />
              {relay && (
                <p role="status" className="text-muted-foreground text-sm">
                  {answer?.kind === "refused"
                    ? t("relays.refused", { origin: location.origin })
                    : answer?.kind === "unreachable"
                      ? t("relays.unreachable")
                      : t("pair.relay", { host: new URL(relay).host })}
                </p>
              )}
              {finding === "offer" && asked && local.answered && !local.nodes.length && (
                <p role="status" className="text-muted-foreground text-sm">
                  {t("pair.notHere")}
                </p>
              )}
              {finding === "blocked" && (
                <p role="status" className="text-muted-foreground text-sm">
                  {t("pair.localBlocked")}
                </p>
              )}
            </div>
            {/* A browser starts no Network of its own: one starts where Vandra is installed. */}
            <Popover open={starting} onOpenChange={setStarting}>
              <PopoverTrigger
                render={
                  <Button
                    variant="link"
                    className={`text-muted-foreground ${two ? "@3xl:hidden" : ""}`}
                  />
                }
              >
                {t("pair.newNetwork")}
              </PopoverTrigger>
              <PopoverContent sheetTitle={t("pair.start")}>
                <Button
                  size="lg"
                  className="h-11"
                  render={<a href={site} target="_blank" rel="noopener noreferrer" />}
                >
                  {t("pair.download")}
                </Button>
              </PopoverContent>
            </Popover>
          </div>
          {two && (
            <>
              <div
                aria-hidden
                className={`hidden w-px self-stretch bg-border @3xl:col-start-2 @3xl:row-start-1 @3xl:block ${middle ? "@3xl:row-span-3" : "@3xl:row-span-2"}`}
              />
              <h2 className="hidden text-center font-medium @3xl:col-start-3 @3xl:row-start-1 @3xl:block">
                {t("pair.start")}
              </h2>
              <Button
                size="lg"
                className={`hidden h-11 w-full @3xl:col-start-3 @3xl:inline-flex ${middle ? "@3xl:row-start-3" : "@3xl:row-start-2"}`}
                render={<a href={site} target="_blank" rel="noopener noreferrer" />}
              >
                {t("pair.download")}
              </Button>
            </>
          )}
        </div>
        <Manuals />
      </div>
    </main>
  );
}

// While the page waits, a Node may come online on its network: ask again
// now and then, while the page is shown.
const nearbyEvery = 5000;

// useRelay is what relay last said: its Nodes on this browser's network,
// or why it did not list them; asked again now and then while the page is
// shown.
function useRelay(relay: string | undefined): RelayAnswer | undefined {
  const [heard, setHeard] = useState<{ relay: string; answer: RelayAnswer }>();
  useEffect(() => {
    if (!relay) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const ask = async () => {
      if (document.visibilityState === "visible") {
        const got = await askRelay(relay, abort.signal);
        if (abort.signal.aborted) return;
        setHeard({ relay, answer: got });
      }
      timer = setTimeout(() => void ask(), nearbyEvery);
    };
    void ask();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [relay]);
  return heard && heard.relay === relay ? heard.answer : undefined;
}

// useLocalAccess is whether the browser lets this page reach this
// computer, as it says without asking the person, while active.
function useLocalAccess(active: boolean): LocalAccess | undefined {
  const [access, setAccess] = useState<LocalAccess>();
  useEffect(() => {
    if (!active) return;
    let stop: (() => void) | undefined;
    let done = false;
    void localAccess(navigator.permissions, setAccess).then((s) => {
      if (done) s();
      else stop = s;
    });
    return () => {
      done = true;
      stop?.();
    };
  }, [active]);
  return access;
}

// useLocal is the Node of this computer, where this browser may reach it
// at its loopback address, and the Nodes it hears on the local network:
// asked again now and then while the page is shown.
function useLocal(active: boolean): { nodes: NearbyNode[]; answered: boolean } {
  const [nodes, setNodes] = useState<NearbyNode[]>([]);
  const [answered, setAnswered] = useState(false);
  useEffect(() => {
    if (!active) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const ask = async () => {
      if (document.visibilityState === "visible") {
        const list = await fetchLocal(abort.signal);
        if (abort.signal.aborted) return;
        setNodes((was) => (same(was, list) ? was : list));
        setAnswered(true);
      }
      timer = setTimeout(() => void ask(), nearbyEvery);
    };
    void ask();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [active]);
  return { nodes, answered };
}

// useFound is the Nodes the phone app finds on the local network while
// the page is shown, and whether it looks for them.
function useFound(): { found: NearbyNode[]; searching: boolean } {
  const [found, setFound] = useState<NearbyNode[]>([]);
  const [searching, setSearching] = useState(false);
  useEffect(() => {
    const stop = shellDiscovery((nodes) => {
      const list = parseFound(nodes);
      setFound((was) => (same(was, list) ? was : list));
    });
    setSearching(stop !== undefined);
    return stop;
  }, []);
  return { found, searching };
}

const sameKey = (a: NearbyNode, b: NearbyNode) => hex(a.key) === hex(b.key);

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

const same = (a: NearbyNode[], b: NearbyNode[]) =>
  a.length === b.length &&
  a.every((n, i) => sameKey(n, b[i]!) && n.name === b[i]!.name && n.url === b[i]!.url);
