import { CommandLineIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  API,
  type CommandPort,
  command,
  decodeAgentProcess,
  followCommand,
  PROCESSES,
} from "@vandra/app";
import { type ReactNode, useContext, useEffect, useMemo, useState } from "react";
import type { BrowserPage } from "@/components/browser";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { toast } from "@/components/ui/toast";
import { ViewerStatusButton } from "@/components/viewer";
import { useCollection } from "../node/hooks.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { useNow } from "./BackgroundWorkButton.tsx";
import {
  commandPageId,
  commandTaskOf,
  elapsed,
  type Followed,
  followed,
  outcome,
} from "./commandOutput.ts";
import { useOpenPages, useShow, useUpdatePage } from "./preview.tsx";
import { portLabel, portsOf } from "./runningCommands.ts";
import { SubagentsContext } from "./Subagent.tsx";
import { duration } from "./turns.ts";

// retryAfter is how long a follow that failed waits to start again.
const retryAfter = 3000;

// useOpenCommand opens the page of a background command of the
// conversation, by its task, with title until the Node says what it is;
// undefined where its output can not be followed, as for a guest, who
// reads no subagents either.
export function useOpenCommand(): ((task: string, title: string) => void) | undefined {
  const show = useShow();
  const reads = useContext(SubagentsContext);
  if (!show || !reads) return undefined;
  return (task, title) => show(commandPage(reads.session, task, title));
}

// commandPage is the panel's page of a background command: what it
// printed, in a terminal, following its end while it runs.
export function commandPage(
  session: string,
  task: string,
  title: string,
  f?: Followed,
  status?: ReactNode,
): BrowserPage {
  return {
    id: commandPageId(session, task),
    title: f?.command || title,
    icon: <HugeiconsIcon icon={CommandLineIcon} strokeWidth={2} />,
    content: {
      type: "terminal",
      output: f ? terminalText(f) : "",
      live: !f?.ended,
      ...(status ? { status } : {}),
    },
  };
}

const dim = (s: string) => `\x1b[2m${s}\x1b[0m`;

// terminalText is what a terminal shows of it: where and what it ran,
// then what it printed.
function terminalText(f: Followed): string {
  const head = `${f.cwd ? `${dim(f.cwd)}\n` : ""}$ ${f.command}\n`;
  const cut = f.truncated ? `${dim("…")}\n` : "";
  const none = f.recorded ? "" : `${dim(t("command.unrecorded"))}\n`;
  return head + cut + none + f.text;
}

// statusOf says how it stands, and how long it ran: "Running · 1m 4s".
function statusOf(f: Followed, now: number): string {
  const ms = elapsed(f, now);
  const code = f.exitCode !== undefined ? String(f.exitCode) : "";
  const word = {
    running: t("command.running"),
    exited: code ? t("command.exitedWith", { code }) : t("command.exited"),
    failed: code ? t("command.failedWith", { code }) : t("command.failed"),
    stopped: t("command.stopped"),
    ended: t("command.ended"),
  }[outcome(f)];
  return ms === undefined ? word : `${word} · ${duration(ms)}`;
}

// CommandFollowers follows the background commands of session whose
// pages the panel shows, and only those, keeping their pages up to date.
export function CommandFollowers({ client, session }: { client: Remote; session: string }) {
  const open = useOpenPages();
  const tasks = [...open].flatMap((id) => commandTaskOf(id, session) || []);
  if (!tasks.length) return null;
  return <OpenCommands client={client} session={session} tasks={tasks} />;
}

function OpenCommands({
  client,
  session,
  tasks,
}: {
  client: Remote;
  session: string;
  tasks: string[];
}) {
  const row = useCollection(client, PROCESSES)?.find((r) => r.id === session);
  const ports = useMemo(() => (row ? decodeAgentProcess(row.data).commandPorts : []), [row]);
  return tasks.map((task) => (
    <CommandFollower
      key={commandPageId(session, task)}
      client={client}
      session={session}
      task={task}
      listeners={ports}
    />
  ));
}

function CommandPorts({ ports }: { ports: number[] }) {
  if (ports.length < 2) return portLabel(ports);
  return (
    <Popover>
      <PopoverTrigger render={<ViewerStatusButton />}>{portLabel(ports)}</PopoverTrigger>
      <PopoverContent side="top" align="end" sheetTitle="TCP">
        TCP {ports.join(", ")}
      </PopoverContent>
    </Popover>
  );
}

function StopCommand({
  client,
  session,
  task,
  run,
}: {
  client: Remote;
  session: string;
  task: string;
  run: string;
}) {
  const [pending, setPending] = useState(false);
  const stop = async () => {
    setPending(true);
    try {
      await command(client, API.commandStop, { session, task, run });
    } catch (err) {
      toast.add({ title: privateText(String(err)) });
    } finally {
      setPending(false);
    }
  };
  return (
    <ViewerStatusButton disabled={pending} onClick={stop}>
      {pending ? t("messages.stop.pending") : t("session.stop")}
    </ViewerStatusButton>
  );
}

function CommandFollower({
  client,
  session,
  task,
  listeners,
}: {
  client: Remote;
  session: string;
  task: string;
  listeners: CommandPort[];
}) {
  const update = useUpdatePage();
  const [f, setFollowed] = useState<Followed>();
  const masked = useMasking();
  const [error, setError] = useState<string>();
  const [attempt, setAttempt] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new attempt follows again
  useEffect(() => {
    let live = true;
    let end: (() => void) | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    void (async () => {
      try {
        const follow = await followCommand(client, session, task);
        end = follow.end;
        if (!live) return follow.end();
        setError(undefined);
        for (let m = await follow.next(); m && live; m = await follow.next()) {
          const next = m;
          setFollowed((prev) => followed(prev, next));
        }
      } catch (e) {
        if (!live) return;
        setError(e instanceof Error ? e.message : String(e));
        retry = setTimeout(() => setAttempt((n) => n + 1), retryAfter);
      }
    })();
    return () => {
      live = false;
      end?.();
      clearTimeout(retry);
    };
  }, [client, session, task, attempt]);
  const now = useNow(f !== undefined && !f.ended);
  useEffect(() => {
    if (!update || (!f && !error)) return;
    const status = error
      ? privateText(t("command.lost", { error }), masked)
      : f && statusOf(f, now);
    const ports = f && !f.ended && !error ? portsOf(listeners, task) : [];
    const bar =
      !error && f && (f.stopRun || ports.length) ? (
        <span className="inline-flex min-w-0 items-center gap-2">
          <span className="truncate">{status}</span>
          {ports.length > 0 && <CommandPorts ports={ports} />}
          {f.stopRun && (
            <StopCommand
              key={f.stopRun}
              client={client}
              session={session}
              task={task}
              run={f.stopRun}
            />
          )}
        </span>
      ) : (
        status
      );
    update(commandPage(session, task, task, f, bar));
  }, [client, update, session, task, f, error, now, listeners, masked]);
  return null;
}
