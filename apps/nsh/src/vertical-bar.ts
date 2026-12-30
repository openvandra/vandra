import { cleanup, effect, platform, signal } from "nsh";
import { ShellBar } from "vandra-mobile";
import type { Page } from "./client/page-history.ts";
import type { en } from "./shared/locales/en.ts";

/** What the vertical bar's buttons show: BarShows.swift reads it. */
export interface BarShows {
  area: "projects" | "settings" | "usage" | "devices" | "providers" | "plugins" | "sharing";
  /** The projects' list shows: the projects button is lit. */
  projects: boolean;
  /** The side panel's button: none where the page has no panel. */
  panel: "none" | "closed" | "open";
  back: boolean;
  forward: boolean;
  scheme: "system" | "light" | "dark";
  /** The buttons' names, for VoiceOver and where the system lists them. */
  names: Record<"more" | BarButton, string>;
  menu: { id: string; label: string; group?: string; checked?: boolean }[];
}

/** barArea is the bar's area a page is in; area is its sidebar's title. */
export function barArea(page: Page, area: string | undefined): BarShows["area"] {
  if (area === "Settings") return "settings";
  if (area === "Network") return "devices";
  if (area === "Providers") return "providers";
  if (page === "plugins") return "plugins";
  if (area === "Sharing") return "sharing";
  return page === "usage" ? "usage" : "projects";
}

/**
 * Where the projects' list stands: over is as a sheet, on the outer screen and
 * where the inner one is too narrow for the list and the page; docked beside
 * the page otherwise. here: the list is the button's own on this page.
 */
type ProjectsList = { over: boolean; here: boolean; sheet: boolean; docked: boolean };

/** projectsShown is whether the projects button is lit: a tap hides the list. */
export function projectsShown({ over, here, sheet, docked }: ProjectsList): boolean {
  return over ? sheet : here && docked;
}

/** projectsTap is what a tap on it does: as the web app's barProjects.ts. */
export function projectsTap(list: ProjectsList): "hide" | "show" | "go" {
  if (projectsShown(list)) return "hide";
  return list.here ? "show" : "go";
}

/** barButtonNames is what the bar's buttons are called, in text's language. */
export function barButtonNames(text: (key: keyof typeof en) => string): BarShows["names"] {
  return {
    more: text("rail.more"),
    settings: text("settings.title"),
    usage: text("usage.title"),
    network: text("network.title"),
    panel: text("bar.panel"),
    back: text("app.back"),
    forward: text("app.forward"),
    projects: text("projects.title"),
  };
}

/** The words of the menu's lines, by their ids in the web app's barMenu. */
export const barLabels: Record<string, keyof typeof en> = {
  providers: "providers.title",
  sharing: "sharing.title",
  "scheme.system": "scheme.option.system",
  "scheme.light": "scheme.option.light",
  "scheme.dark": "scheme.option.dark",
  enterSends: "enter.sends",
};

const buttons = ["settings", "usage", "network", "panel", "back", "forward", "projects"] as const;
export type BarButton = (typeof buttons)[number];

/**
 * What the bar says: its side of the screen, where it ends, or a tap, with the
 * turn of the bar it was on.
 */
export type BarEvent =
  | { edge: boolean }
  | { foot: number }
  | { tap: BarButton; turn: number }
  | { menu: string; turn: number };

/** parseBarEvent reads what the bar says; undefined if it is nothing known. */
export function parseBarEvent(text: string): BarEvent | undefined {
  let event: Record<string, unknown>;
  try {
    event = JSON.parse(text);
  } catch {
    return undefined;
  }
  if (typeof event?.edge === "string") return { edge: event.edge !== "none" };
  if (typeof event?.foot === "number") return { foot: event.foot };
  if (typeof event?.turn !== "number") return undefined;
  if (typeof event.menu === "string") return { menu: event.menu, turn: event.turn };
  const tap = buttons.find((button) => button === event.tap);
  return tap && { tap, turn: event.turn };
}

type Taps = { onTap: (button: BarButton) => void; onMenu: (id: string) => void };

// One bar for the process: the workspace shown has it, as Networks change.
const present = signal(false);
const foot = signal(24);
let taps: Taps | undefined;
let listening = false;
// Each time a workspace's bar comes up is a turn: a tap still on its way from
// one that has gone is not for the one that came after.
let turns = 0;
let turn: number | undefined;

function hear(event: BarEvent) {
  if ("edge" in event) present.set(event.edge);
  else if ("foot" in event) foot.set(event.foot);
  // On its own, as a button's press: one that fails does not end the listening.
  else
    queueMicrotask(() => {
      if (event.turn !== turn) return;
      if ("tap" in event) taps?.onTap(event.tap);
      else taps?.onMenu(event.menu);
    });
}

async function listen() {
  if (listening) return;
  listening = true;
  try {
    if (!(await ShellBar.start())) return;
    for (;;) {
      const text = await ShellBar.next();
      // Nothing for a while; asked again after a pause, however soon that was.
      if (!text) {
        await new Promise((done) => setTimeout(done, 100));
        continue;
      }
      const event = parseBarEvent(text);
      if (event) hear(event);
    }
  } catch {
    // No bar: the app keeps its own buttons.
    present.set(false);
  }
}

/**
 * verticalBar puts the workspace's buttons in the bar an iPhone Duo has at
 * its screen's end, and says whether it is there. shows is what they show;
 * undefined, and the bar is away.
 */
export function verticalBar(shows: () => BarShows | undefined, on: Taps) {
  if (platform.os !== "ios" || platform.idiom !== "phone")
    return { present: () => false, foot: () => 24 };
  taps = on;
  void listen();
  let sent = "";
  const send = (next: string) => {
    if (next === sent) return;
    sent = next;
    void ShellBar.show(next).catch(() => present.set(false));
  };
  let own: number | undefined;
  effect(() => {
    const next = shows();
    if (taps !== on) return;
    if (next && own === undefined) own = turn = ++turns;
    else if (!next) own = turn = undefined;
    send(JSON.stringify(next ? { turn: own, ...next } : null));
  });
  cleanup(() => {
    if (taps !== on) return;
    taps = turn = undefined;
    send("null");
  });
  return { present: () => present(), foot: () => foot() };
}
