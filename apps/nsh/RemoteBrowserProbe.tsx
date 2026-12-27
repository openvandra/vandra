import { Button } from "agentui/native";
import { colorScheme, mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { RemoteBrowser, type RemoteBrowserLayout } from "./src/views/RemoteBrowser.tsx";

// A page's picture, as the client hands one over: a page takes input only once it shows one.
const picture =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACklEQVR4nGNoAAAAggCBd81ytgAAAABJRU5ErkJggg==";

mount(() => {
  const layout = signal<RemoteBrowserLayout>({
    tabs: [
      {
        id: "sample-a",
        pane: "left",
        pages: [{ title: "Example A", url: "https://example.com/a" }],
        index: 0,
      },
      {
        id: "sample-b",
        pane: "right",
        pages: [
          { title: "Example B", url: "https://example.com/b" },
          { title: "Example B settings", url: "https://example.com/settings" },
        ],
        index: 1,
      },
    ],
    active: "sample-a",
    panes: [
      { id: "left", active: "sample-a" },
      { id: "right", active: "sample-b" },
    ],
  });
  const uncertain = signal(false);
  const missingBrowser = signal(false);
  const mediaRequest = signal(false);
  const tabs = () =>
    layout().tabs.map((tab) => ({
      ...tab,
      console: [{ id: "sample-error", level: "error" as const, text: "Error: example" }],
      remote: {
        frame: {
          src: picture,
          width: 400,
          height: 300,
        },
      },
    }));
  void Storage.setItem("remote-ready", "true");
  return (
    <Window id="remote" title="Remote browser">
      <View class="flex-1">
        <Button
          testID="remote-theme"
          onPress={() => setColorScheme(colorScheme() === "dark" ? "light" : "dark")}
        >
          Appearance
        </Button>
        <Button testID="remote-uncertain" onPress={() => uncertain.set(true)}>
          Simulate uncertainty
        </Button>
        <Button testID="remote-missing" onPress={() => missingBrowser.set(true)}>
          Simulate missing browser
        </Button>
        <Button testID="remote-media" onPress={() => mediaRequest.set(true)}>
          Simulate media request
        </Button>
        <RemoteBrowser
          tabs={tabs()}
          active={layout().active}
          panes={layout().panes}
          installation={missingBrowser() ? { state: "missing" } : undefined}
          onInstall={() => {
            void Storage.setItem("remote-install", "true");
          }}
          mediaRequest={
            mediaRequest()
              ? {
                  id: "sample-request",
                  tab: "sample-b",
                  site: "example.com",
                  audio: true,
                  video: true,
                  audioDevices: [{ id: "sample-mic", label: "Example microphone" }],
                  videoDevices: [{ id: "sample-camera", label: "Example camera" }],
                }
              : undefined
          }
          onMediaAnswer={(tab, id, choice) => {
            void Storage.setItem("remote-media-answer", JSON.stringify({ tab, id, choice }));
            mediaRequest.set(false);
          }}
          onMediaPickFile={async () => ({ id: "sample-file", name: "example.wav" })}
          commands={uncertain() ? [{ tab: "sample-b", phase: "uncertain" }] : []}
          onCheckCommand={(tab) => {
            void Storage.setItem("remote-check", tab);
          }}
          onNew={() => {
            const current = layout();
            layout.set({
              ...current,
              tabs: [
                ...current.tabs,
                {
                  id: "sample-new",
                  pane: "left",
                  pages: [{ title: "New tab", url: "" }],
                  index: 0,
                },
              ],
              active: "sample-new",
              panes: current.panes?.map((pane) =>
                pane.id === "left" ? { ...pane, active: "sample-new" } : pane,
              ),
            });
          }}
          onLayout={(value) => {
            layout.set(value);
            void Storage.setItem("remote-layout", JSON.stringify(value));
          }}
          onNavigate={(tab, page, action) => {
            void Storage.setItem("remote-navigation", JSON.stringify({ tab, page, action }));
          }}
          onReload={(id) => {
            void Storage.setItem("remote-reload", id);
          }}
          onInput={(id, input) => {
            if (input.type === "pointer" && input.action === "down")
              void Storage.setItem("remote-input", id);
          }}
          onAskAgent={(id, message) => {
            void Storage.setItem("remote-ask", `${id}:${message.id}`);
          }}
        />
      </View>
    </Window>
  );
});
