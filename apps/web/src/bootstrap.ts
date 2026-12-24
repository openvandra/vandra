import { isImportFailure, recoverImport } from "./shared/importRecovery.ts";

addEventListener("vite:preloadError", (event) => {
  if (recoverImport()) event.preventDefault();
});
addEventListener("unhandledrejection", (event) => {
  if (isImportFailure(event.reason) && recoverImport()) event.preventDefault();
});

// Keep the reload control outside the React root, even if the crash page fails.
function showFailure(message?: string, label?: string) {
  const notice = document.getElementById("startup-error")!;
  const button = notice.querySelector("button")!;
  if (message) notice.querySelector("p")!.textContent = message;
  if (label) button.textContent = label;
  button.onclick = () => location.reload();
  document.getElementById("root")!.hidden = true;
  notice.hidden = false;
}

void import("./main.tsx")
  .then(({ start }) => start(showFailure))
  .catch((error: unknown) => {
    showFailure();
    if (isImportFailure(error) && recoverImport()) return;
    console.error(error);
  });
