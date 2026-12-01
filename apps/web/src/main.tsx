import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { FirstLaunch } from "./sessions/FirstLaunch.tsx";
import { CatchCrash } from "./shared/Crashed.tsx";
import { initializeLanguage } from "./shared/language.ts";
import "./shared/pageState.ts";
import { appPage, describeError, reportError } from "./shared/shell.ts";
import "./shared/theme.ts";
import { followUpdates } from "./shared/update.ts";
import "./app.css";

followUpdates();
addEventListener("error", (e) => reportError(describeError(e.error ?? e.message)));
addEventListener("unhandledrejection", (e) => reportError(describeError(e.reason)));

void initializeLanguage().then(() => {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <CatchCrash>
        {/* The macOS or Windows app serves this page itself until its Node starts. */}
        {appPage(location) ? <FirstLaunch /> : <App />}
      </CatchCrash>
    </StrictMode>,
  );
});
