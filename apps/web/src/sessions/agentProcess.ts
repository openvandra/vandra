import type { Row } from "@openvandra/keywire/state";
import { type AgentProcess, decodeAgentProcess } from "@vandra/app";
import { getMessageLocale } from "../shared/messages.ts";

const mib = 2 ** 20;

// memoryText words a byte count: whole megabytes
// below a gigabyte, then gigabytes to a tenth.
export function memoryText(bytes: bigint, locale: string = getMessageLocale()): string {
  const m = Number(bytes) / mib;
  if (m >= 1024) {
    return new Intl.NumberFormat(locale, {
      style: "unit",
      unit: "gigabyte",
      maximumFractionDigits: 1,
    }).format(m / 1024);
  }
  return new Intl.NumberFormat(locale, {
    style: "unit",
    unit: "megabyte",
    maximumFractionDigits: 0,
  }).format(m);
}

// RunningProcess is one row of "processes": the agent process running for
// a session.
export interface RunningProcess {
  session: string;
  process: AgentProcess;
}

export function processBytes(p: AgentProcess): bigint {
  return p.footprintBytes ?? p.rssBytes;
}

// heaviestFirst is the rows of "processes", the most memory first.
export function heaviestFirst(rows: readonly Row[]): RunningProcess[] {
  return rows
    .map((r) => ({ session: r.id, process: decodeAgentProcess(r.data) }))
    .sort((a, b) =>
      processBytes(a.process) === processBytes(b.process)
        ? a.session.localeCompare(b.session)
        : processBytes(a.process) > processBytes(b.process)
          ? -1
          : 1,
    );
}

// Elsewhere is what a session's process runs with where it is not what
// was chosen for the session: running is the provider it runs with, ""
// for the agent's own configuration; the chosen one applies once its work
// ends. carries says that work was left by an earlier Node.
export interface RunningElsewhere {
  running: string;
  carries: boolean;
}

// runningElsewhere says whether session's process (or its running turn,
// when the agent reports no process provider) runs with another provider
// than chosen, where that is known.
export function runningElsewhere(
  row: AgentProcess | undefined,
  chosen: string,
  runningTurnProvider?: string,
): RunningElsewhere | undefined {
  const running = row?.provider ?? runningTurnProvider;
  if (running === undefined || running === chosen) return undefined;
  return { running, carries: row?.carries ?? false };
}
