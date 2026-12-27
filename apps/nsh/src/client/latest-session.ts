import type { Mirror, MirrorCopy, Remote } from "@openvandra/keywire/state";
import { decodeSession, SESSIONS, type Session, SessionState } from "@vandra/app";

const ANSWER_MS = 10_000;

// latestSession asks the Node for a session as it is now, or undefined where it
// has none: a list held here can be from before the link was last lost, and
// nothing says when it has caught up again.
export function latestSession(
  remote: Pick<Remote, "mirror">,
  held: MirrorCopy | undefined,
  id: string,
  within = ANSWER_MS,
): Promise<Session | undefined> {
  return new Promise((resolve, reject) => {
    let mirror: Mirror | undefined;
    const timer = setTimeout(() => {
      mirror?.close();
      reject(new Error("The Node did not say how the conversation is now. Send again."));
    }, within);
    mirror = remote.mirror(
      SESSIONS,
      () => {
        if (!mirror?.live) return;
        clearTimeout(timer);
        const row = mirror.get(id);
        mirror.close();
        resolve(row && decodeSession(row.data));
      },
      held,
    );
  });
}

// untouched says whether nothing was ever said in a session made for a message:
// one that was used, or put away, is somebody's by now.
export const untouched = (session: Session | undefined) =>
  !!session &&
  !session.turns &&
  !session.activeMs &&
  !session.userSent &&
  !session.unlisted &&
  !session.removed &&
  !session.elsewhere &&
  session.state !== SessionState.RUNNING &&
  session.state !== SessionState.CANCELLING;
