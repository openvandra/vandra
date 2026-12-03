void import("./main.tsx")
  .then(({ start }) => start())
  .catch((error: unknown) => {
    console.error(error);
    document.getElementById("startup-mark")!.hidden = true;
    const notice = document.getElementById("startup-error")!;
    notice.hidden = false;
    notice.querySelector("button")!.addEventListener("click", () => location.reload());
  });
