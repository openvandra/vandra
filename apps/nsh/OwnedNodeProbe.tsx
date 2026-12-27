import "./src/runtime/message-channel.ts";
import { cleanup, mount, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import fixture from "./.nsh/owned-key.json";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

// The helper lifecycle is tested in Rust. This fixture exercises its actual
// app-key response through keywire and the native first-run controls.
mount(() => {
  const client = new NativeClient();
  const busy = signal(false);
  const owned = signal(false);
  const error = signal("");
  cleanup(
    client.watch((state) => {
      void Storage.setItem(
        "owned-client",
        JSON.stringify({
          phase: state.phase,
          connected: state.connected,
          selected: state.selected,
          agents: state.agents.map((agent) => agent.id),
          sessions: state.sessions.length,
          running: state.sessions.some((s) => s.state === 2),
          error: state.error,
          replies: state.items
            .filter((item) => item.kind.case === "agent")
            .map((item) => (item.kind.case === "agent" ? item.kind.value.text : "")),
        }),
      );
    }),
  );
  cleanup(() => {
    void client.close();
  });
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <NativeApp
        client={client}
        network={{
          attach: async () => {},
          reconnect: async () => {},
          busy,
          owned,
          exists: signal(false),
          error,
          start: async () => {
            busy.set(true);
            try {
              await client.connectOwned(JSON.stringify(fixture));
              owned.set(true);
            } catch (cause) {
              error.set(String(cause));
            } finally {
              busy.set(false);
            }
          },
        }}
      />
    </Window>
  );
});
