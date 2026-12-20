import { Markdown } from "@/components/markdown";
import integration from "../manuals/integration.md?raw";
import user from "../manuals/user.md?raw";
import type { Manual } from "./Manuals.tsx";
import { markdownProps } from "./markdownProps.ts";

// Streamdown blocks relative file links. Give the two public cross-links
// local anchors that switch readers without changing the app's route.
const userPage = user.replaceAll("](integration.md)", "](#integration)");
const integrationPage = integration.replaceAll("](user.md)", "](#user)");

// Bundle the same files served publicly so reading in a shell or under
// a path prefix never navigates away from the current device or invite.
export default function ManualReader({
  manual,
  onOpen,
}: {
  manual: Manual;
  onOpen: (name: Manual) => void;
}) {
  return (
    <article
      lang="en"
      className="min-w-0"
      onClickCapture={(event) => {
        const href =
          event.target instanceof Element ? event.target.closest("a")?.getAttribute("href") : null;
        if (href === "#user" || href === "#integration") {
          event.preventDefault();
          onOpen(href === "#user" ? "user" : "integration");
        }
      }}
    >
      <Markdown mode="static" {...markdownProps()}>
        {manual === "user" ? userPage : integrationPage}
      </Markdown>
    </article>
  );
}
