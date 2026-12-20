// @vitest-environment happy-dom
import { createRoot } from "react-dom/client";
import { expect, test, vi } from "vitest";
import { ReleaseNotes } from "./ReleaseNotes.tsx";

test("release note links open exactly once and only after confirmation", async () => {
  const url = "https://example.test/notes";
  localStorage.setItem("vandra.releaseNotes", JSON.stringify([["v1.2.3", `[Details](${url})`]]));
  const initialURL = window.location.href;
  const open = vi.spyOn(window, "open").mockReturnValue(null);
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);

  function button(label: string) {
    return vi.waitFor(() => {
      const target = Array.from(document.querySelectorAll("button")).find(
        (el) => el.textContent === label,
      );
      if (!target?.checkVisibility()) throw new Error(`Missing action: ${label}`);
      return target;
    });
  }

  try {
    root.render(<ReleaseNotes version="1.2.3" client={undefined} />);
    (await button("Release notes")).click();
    (await button("Details")).click();
    const confirm = await button("Open link");
    expect(window.location.href).toBe(initialURL);
    expect(open).not.toHaveBeenCalled();
    confirm.click();
    expect(open.mock.calls.map(([href]) => href)).toEqual([url]);
  } finally {
    root.unmount();
    container.remove();
    open.mockRestore();
    localStorage.removeItem("vandra.releaseNotes");
  }
});
