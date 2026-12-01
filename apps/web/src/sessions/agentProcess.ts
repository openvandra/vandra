import type { Row } from "@bowl42/keywire/state";
import { type AgentProcess, decodeAgentProcess } from "@vandra/app";
import { getMessageLocale } from "../shared/messages.ts";

const mib = 2 ** 20;

// memoryText words a process tree's resident memory: whole megabytes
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

// heaviestFirst is the rows of "processes", the most memory first.
export function heaviestFirst(rows: readonly Row[]): RunningProcess[] {
  return rows
    .map((r) => ({ session: r.id, process: decodeAgentProcess(r.data) }))
    .sort((a, b) =>
      a.process.rssBytes === b.process.rssBytes
        ? a.session.localeCompare(b.session)
        : a.process.rssBytes > b.process.rssBytes
          ? -1
          : 1,
    );
}
