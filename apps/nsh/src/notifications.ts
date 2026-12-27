import { cleanup, effect, lifecycle, Notifications, platform, Storage, signal } from "nsh";
import { currentWindow } from "nsh/desktop";
import type { NativeClient } from "./client/client.ts";
import {
  NoticePermission,
  type NoticePlace,
  Notices,
  noticeBody,
  noticePlace,
  noticeTrouble,
  PressedNotice,
} from "./client/notices.ts";
import type { News } from "./shared/news.ts";
import { sharedText } from "./views/messages.ts";

// A phone's app is suspended soon after it is left, so only a Mac tells.
const tells = platform.os === "macos";

const permission = new NoticePermission(Notifications, {
  read: () => Storage.getItem("notices-asked"),
  write: (value) => Storage.setItem("notices-asked", value),
});

// How often the question for the permission was answered: what the settings say
// changes with it.
const answered = signal(0);

/** Once something was sent there is something to wait for: the time to ask. */
export function askForNotices(): void {
  if (!tells) return;
  void permission
    .ask()
    .catch(() => {})
    .then(() => answered.set(answered() + 1));
}

const words = (news: News) => ({
  title: news.session.title || sharedText("session.untitled"),
  body: noticeBody(news, (what) =>
    sharedText(
      what === "permission"
        ? "request.needsApproval"
        : what === "failed"
          ? "turn.failedStatus"
          : `notice.${what}`,
    ),
  ),
});

const pressed = new PressedNotice();
/** What pressing the notification id comes to, once a client can open it. */
export function pressNotice(id: string): void {
  const place = noticePlace(id);
  if (place) pressed.press(place);
}

/** The reader goes somewhere of their own accord: see PressedNotice.moved. */
export const readerMoved = () => pressed.moved();

/** Opens the conversation made comes to, unless the reader went elsewhere meanwhile. */
export async function openMade(
  made: Promise<string | undefined>,
  open: (id: string) => void,
): Promise<void> {
  const wanted = readerMoved();
  const id = await made;
  if (id && wanted()) open(id);
}

/** Those of a Network that is left are of no use in the next one. */
export function clearNotices(): void {
  if (!tells) return;
  pressed.clear();
  void Notifications.closeAll().catch(() => {});
}

/** Tells of what client's Nodes come to; a press opens that conversation. */
export function useNotifications(
  client: NativeClient,
  viewing: () => string | undefined,
  open: (place: NoticePlace, wanted: () => boolean) => Promise<void>,
): void {
  if (!tells) return;
  const here = currentWindow();
  let notices: Notices | undefined;
  let last: unknown[] = [];
  cleanup(
    client.watch((state) => {
      void pressed.settle(client, open);
      if (state.phase === "unpaired" && notices) {
        notices = undefined;
        clearNotices();
      }
      if (state.phase !== "paired" || !state.nodeId) return;
      // It publishes with every piece of a reply; these lists change with a turn.
      const now = [state.nodeId, state.sessions, state.requests, state.sidebarNodes];
      if (notices && now.every((value, i) => value === last[i])) return;
      last = now;
      notices ??= new Notices(state.networkId, Notifications, words);
      // A closed window is only hidden, and the app may still be the active one.
      const looking = lifecycle() === "active" && here.state()?.visible !== false;
      const session = looking ? viewing() : undefined;
      notices.update(
        [
          { key: state.nodeId, sessions: state.sessions, requests: state.requests },
          ...state.sidebarNodes,
        ],
        session ? { node: state.nodeId, session } : undefined,
      );
    }),
  );
  cleanup(
    Notifications.on("press", ({ id }) => {
      pressNotice(id);
      // It may be minimized, behind others or hidden.
      here.focus();
      void pressed.settle(client, open);
    }),
  );
}

/**
 * What stands in the way of notifications, read anew when the app is come back
 * to and when the permission was answered.
 */
export function noticesTrouble(): () => "off" | "unavailable" | undefined {
  const trouble = signal<"off" | "unavailable" | undefined>(undefined);
  if (tells)
    effect(() => {
      answered();
      if (lifecycle() !== "active") return;
      void Promise.all([Notifications.permission(), permission.asked()])
        .then(([now, asked]) => trouble.set(noticeTrouble(now, asked)))
        .catch(() => {});
    });
  return trouble;
}
