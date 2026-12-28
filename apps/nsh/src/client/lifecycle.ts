import { cleanup, effect, lifecycle } from "nsh";
import { Application, currentWindow } from "nsh/desktop";
import type { NativeClient } from "./client.ts";
import { isPhone } from "./device-os.ts";

export function resumeOnForeground(client: Pick<NativeClient, "checkConnection" | "suspend">) {
  let last: number | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  // A desktop can sleep with the window still active. Wall time advances
  // even when the runtime suspends its timers.
  const tick = () => {
    const now = Date.now();
    client.checkConnection(last !== undefined && (now < last || now - last >= 10_000));
    last = now;
    timer = setTimeout(tick, 5000);
  };
  // The application and the window may report the same return. Start one
  // timer and check once, without turning the first focus into a wake.
  const foreground = (active: boolean) => {
    if (!active) {
      clearTimeout(timer);
      timer = undefined;
    } else if (timer === undefined) {
      const returning = last !== undefined;
      last = Date.now();
      timer = setTimeout(tick, 5000);
      if (returning) client.checkConnection(true);
    }
  };
  effect(() => {
    const state = lifecycle();
    foreground(state === "active");
    if (state === "background" && isPhone()) {
      last = Date.now();
      client.suspend();
    }
  });
  if (!isPhone()) {
    // Moving between windows need not change application lifecycle at all.
    // A hidden desktop window still receives notifications and transfers.
    const here = currentWindow();
    let previous = false;
    effect(() => {
      const view = here.state();
      if (!view) return;
      const focused = view.visible && view.focused;
      if (previous === focused) return;
      previous = focused;
      foreground(focused);
    });
  }
  cleanup(() => clearTimeout(timer));
}

// storeOnLeave stores drafts and local sidebar read state as the app is left
// or quits: it may not come back to a timer. nsh waits 200 ms at most for what
// runs at quit; Storage is done once its own thread has the text, which it
// writes out before it ends.
export function storeOnLeave(client: Pick<NativeClient, "drafts" | "sidebarSeen">) {
  const flush = () => {
    void client.drafts.flush();
    void client.sidebarSeen.flush();
  };
  effect(() => {
    if (lifecycle() !== "active") flush();
  });
  cleanup(
    Application.on("quit", async () => {
      await Promise.all([client.drafts.flush(), client.sidebarSeen.flush()]);
    }),
  );
}
