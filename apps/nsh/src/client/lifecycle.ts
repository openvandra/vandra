import { cleanup, effect, lifecycle } from "nsh";
import { Application } from "nsh/desktop";
import type { NativeClient } from "./client.ts";

export function resumeOnForeground(client: Pick<NativeClient, "resume">) {
  let backgrounded = false;
  effect(() => {
    if (lifecycle() === "background") backgrounded = true;
    if (lifecycle() === "active" && backgrounded) {
      backgrounded = false;
      void client.resume();
    }
  });
}

// storeOnLeave stores the drafts as the app is left or quits: it may not come
// back to a timer. nsh waits 200 ms at most for what runs at quit; Storage is
// done once its own thread has the text, which it writes out before it ends.
export function storeOnLeave(client: Pick<NativeClient, "drafts">) {
  effect(() => {
    if (lifecycle() !== "active") void client.drafts.flush();
  });
  cleanup(Application.on("quit", () => client.drafts.flush()));
}
