import "./src/runtime/message-channel.ts";
import { cleanup, mount } from "nsh";
import { Application, Window, type WindowRef } from "nsh/desktop";
import { isPhone } from "./src/client/device-os.ts";
import { DesktopStart } from "./src/DesktopStart.tsx";
import { NetworkShell } from "./src/NetworkShell.tsx";
import { sweepShares } from "./src/share-file.ts";

mount(() => {
  if (isPhone()) {
    void sweepShares();
    return (
      <Window titleBar={{ style: "hidden" }} id="main" title="Vandra NSH">
        <NetworkShell />
      </Window>
    );
  }
  // Closing the window leaves a Mac app running. It is only hidden, for the client
  // in it is what notifies; the Dock tells that it was asked for again.
  let main: WindowRef | undefined;
  cleanup(Application.on("reopen", () => main?.focus()));
  return (
    <Window
      ref={(node) => {
        main = node;
      }}
      closeOnPress={false}
      onClosePress={() => main?.hide()}
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <DesktopStart />
    </Window>
  );
});
