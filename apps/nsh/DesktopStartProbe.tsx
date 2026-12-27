import "./src/runtime/message-channel.ts";
import { mount } from "nsh";
import { Window } from "nsh/desktop";
import { ManagedNode } from "vandra-keychain";
import { DesktopStart } from "./src/DesktopStart.tsx";

mount(() => {
  let held = true;
  return (
    <Window id="main" title="Desktop startup">
      <DesktopStart
        claim={async () => {
          if (!held) return ManagedNode.claim();
          held = false;
          return false;
        }}
      />
    </Window>
  );
});
