import { isImportFailure, recoverImport } from "./shared/importRecovery.ts";

addEventListener("vite:preloadError", (event) => {
  if (recoverImport()) event.preventDefault();
});
addEventListener("unhandledrejection", (event) => {
  if (isImportFailure(event.reason) && recoverImport()) event.preventDefault();
});

void import("./main.tsx")
  .then(({ start }) => start())
  .catch((error: unknown) => {
    if (isImportFailure(error) && recoverImport()) return;
    console.error(error);
    document.getElementById("startup-mark")!.hidden = true;
    const notice = document.getElementById("startup-error")!;
    notice.hidden = false;
    notice.querySelector("button")!.addEventListener("click", () => location.reload());
  });
