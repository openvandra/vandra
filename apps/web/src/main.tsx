import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { FirstLaunch } from "./sessions/FirstLaunch.tsx";
import { CatchCrash } from "./shared/Crashed.tsx";
import { initializeLanguage } from "./shared/language.ts";
import { maskSelection } from "./shared/masking.ts";
import "./shared/pageState.ts";
import { appPage, reportError } from "./shared/shell.ts";
import { followStandaloneViewport } from "./shared/standaloneViewport.ts";
import "./shared/theme.ts";
import { followUpdates } from "./shared/update.ts";
import "./app.css";

// A wheel or trackpad past an end would otherwise rubber-band the whole
// page in WebKit, frame and title bar controls with it. Set on every
// screen, not only the app's; a screen taller than the window still
// scrolls, it only stops bouncing.
for (const el of [document.documentElement, document.body]) {
  el.style.overscrollBehavior = "none";
}

addEventListener("copy", maskSelection, true);
addEventListener("cut", maskSelection, true);
followStandaloneViewport();
followUpdates();
addEventListener("error", (e) => reportError(e.error ?? e.message, "runtime"));
addEventListener("unhandledrejection", (e) => reportError(e.reason, "rejection"));

export async function start() {
  await initializeLanguage();
  const Page =
    location.pathname === "/join-node"
      ? (await import("./sessions/NodeEnrollment.tsx")).NodeEnrollment
      : appPage(location)
        ? FirstLaunch
        : App;
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <CatchCrash>
        <Page />
      </CatchCrash>
    </StrictMode>,
  );
}
