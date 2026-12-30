import { create } from "@bufbuild/protobuf";
import { RequestSchema, SessionSchema, SessionState, sessionUri, TurnStatus } from "@vandra/app";
import { AgentApp, AgentAppSidebar, Button, Text } from "agentui/native";
import { computed, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import type { SidebarNode } from "./src/client/sidebar-catalog.ts";
import { sidebarNavigation } from "./src/client/sidebar-navigation.ts";

const net = new Uint8Array(32).fill(17);
const resource = "0102030405060708090a0b0c0d0e0f10";
const lead = "aaaaaaaaaaaaaaaaaaaaaaaaaa";
const branch = "bbbbbbbbbbbbbbbbbbbbbbbbba";
const seed: SidebarNode = {
  key: "local",
  name: "Example",
  resource,
  projects: [],
  requests: [],
  sessions: Array.from({ length: 400 }, (_, i) =>
    create(SessionSchema, {
      id: i === 0 ? lead : i === 2 ? branch : String(i),
      title: "Route " + i,
      state: i === 2 || (i >= 90 && i < 100) ? SessionState.RUNNING : SessionState.IDLE,
      createdMs: BigInt(1000 - i),
      cwd: "/routes/area-" + Math.floor(i / 100),
      parent:
        i === 3
          ? sessionUri(net, resource, branch)
          : i === 1 || i === 2 || i === 4 || i === 89
            ? sessionUri(net, resource, lead)
            : "",
      lastTurn: i === 1 ? { status: TurnStatus.COMPLETED } : undefined,
    }),
  ),
};

mount(() => {
  const model = signal(seed);
  const selected = signal("1");
  const nav = computed((last: ReturnType<typeof sidebarNavigation> | undefined) =>
    sidebarNavigation([model()], seed.key, last, selected()),
  );
  const add = () => {
    const fresh = create(SessionSchema, {
      id: "fresh",
      title: "New route",
      createdMs: 3000n,
      cwd: "/routes/area-0",
    });
    model.set({ ...model(), sessions: [...model().sessions, fresh] });
    selected.set(fresh.id);
  };
  const confirm = () => {
    model.set({
      ...model(),
      sessions: model().sessions.map((s) => (s.id === "fresh" ? { ...s, title: "City route" } : s)),
    });
  };
  let clicks = 0;
  const choose = (id: string) => {
    selected.set(id);
    const n = ++clicks;
    // Inject a mirror frame independently of selection, after the press.
    setTimeout(() => {
      let change = "current only";
      if (n % 5 === 0) {
        const i = 100 - n / 5;
        const sessions = model().sessions.slice();
        sessions[i] = create(SessionSchema, {
          ...sessions[i]!,
          stoppedMs: BigInt(2000 + n),
          state: SessionState.IDLE,
        });
        change = "mirror " + i + " running->idle stoppedMs=0->" + (2000 + n);
        model.set({
          ...model(),
          sessions,
          requests: [create(RequestSchema, { id: "ask", sessionId: "5" })],
        });
      }
      void Storage.setItem(
        "frame",
        JSON.stringify({
          n,
          id,
          change,
          request: n === 5 ? "Route 5 needs attention" : undefined,
        }),
      );
    }, 16);
  };
  return (
    <Window id="routes" title="Routes">
      <View class="flex-1 min-h-0 bg-background">
        <AgentApp
          sidebar={() => (
            <AgentAppSidebar
              layout="tree"
              compactChildren
              newConversations
              onNewConversation={add}
              shown={100}
              defaultProjectsOpen
              projects={nav().projects}
              current={{ conversation: selected() }}
              onSelect={({ target }) => {
                if (target.conversation) choose(target.conversation);
              }}
            />
          )}
        >
          <View testID="outside" class="flex-1 bg-background p-4">
            <Button testID="confirm" onPress={confirm}>
              Confirm
            </Button>
            <Text>{"Viewing " + selected()}</Text>
          </View>
        </AgentApp>
      </View>
    </Window>
  );
});
