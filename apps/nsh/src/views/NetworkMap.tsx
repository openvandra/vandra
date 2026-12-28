import { GlobeIcon } from "@hugeicons/core-free-icons";
import { Text } from "agentui/native";
import {
  Canvas,
  type CanvasRenderingContext2D,
  computed,
  fontScale,
  Path2D,
  signal,
  View,
} from "nsh";
import { Button } from "nsh/base";
import { ink } from "../brand/palette.ts";
import type { NetworkGraph } from "../shared/network.ts";
import type { EdgeStyle } from "../shared/networkLayout.ts";
import { Mark } from "./AgentMark.tsx";
import { sharedText, t } from "./messages.ts";
import { NodeIcon } from "./NodeIcon.tsx";
import { type Diagram, diagram, labels, type Segment } from "./networkDiagram.ts";

const legend = {
  direct: "network.legendDirect",
  through: "network.legendThrough",
  registered: "network.legendRegistered",
} as const;

function pen(cx: CanvasRenderingContext2D, style: EdgeStyle) {
  cx.strokeStyle = ink();
  cx.lineWidth = 1.5;
  cx.lineCap = "round";
  cx.globalAlpha = style === "registered" ? 0.65 : 0.9;
  cx.setLineDash(style === "direct" ? [] : style === "through" ? [6, 4] : [1, 4]);
}

function strokeSegment(cx: CanvasRenderingContext2D, segment: Segment) {
  const points = segment.points;
  pen(cx, segment.style);
  cx.translate(-segment.left, -segment.top);
  const commands = points.map(([x, y], i) => `${i === 0 ? "M" : i % 3 === 1 ? "C" : ""}${x},${y}`);
  cx.stroke(new Path2D(commands.join(" ")));
  // A dash may end in a gap. Pin both ports independently of dash phase.
  cx.fillStyle = ink();
  for (const [x, y] of [points[0]!, points[points.length - 1]!]) {
    cx.beginPath();
    cx.arc(x, y, 2.5, 0, 2 * Math.PI);
    cx.fill();
  }
}

function Sample(props: { style: EdgeStyle }) {
  return (
    <Canvas
      style={{ width: 28, height: 12 }}
      draw={(cx) => {
        pen(cx, props.style);
        cx.stroke(new Path2D("M2,6 L26,6"));
      }}
    />
  );
}

export function NetworkMap(props: { graph: NetworkGraph }) {
  const width = signal(0);
  const scale = () => Math.max(1, fontScale());
  const layout = computed((last: Diagram | undefined) =>
    diagram(props.graph, width(), scale(), last),
  );
  const names = computed(() =>
    labels(props.graph, (layout().tiles[0]?.width ?? width()) < 108 * scale() + 20),
  );
  const name = (id: string) => names().get(id)?.name ?? "—";
  const hint = (id: string) => names().get(id)?.hint;
  const full = (id: string) => [name(id), hint(id)].filter(Boolean).join(" · ");
  const selected = signal("");
  const routes = computed(() => layout().routes.filter((r) => r.ends.includes(selected())));
  const lit = computed(() => new Set(routes().flatMap((r) => r.hops)));
  const columns = computed(() => Math.max(1, Math.floor(width() / (136 * scale()))));
  return (
    <View
      class="w-full min-h-1 gap-3"
      onLayout={({ bounds }) => width.set(Math.floor(bounds.size.width))}
    >
      <If when={layout().tiles.length}>
        <View class="w-full" style={{ height: layout().height }}>
          <Each of={layout().segments} key={(s) => s.id}>
            {(s) => (
              <Canvas
                style={{
                  position: "absolute",
                  left: s().left,
                  top: s().top,
                  width: s().width,
                  height: s().height,
                  opacity: lit().size && !lit().has(s().id) ? 0.15 : 1,
                }}
                draw={(cx) => strokeSegment(cx, s())}
              />
            )}
          </Each>
          <Each of={layout().tiles} key={(n) => n.id}>
            {(n) => (
              <View
                style={{
                  position: "absolute",
                  left: n().left,
                  top: n().top,
                  width: n().width,
                  height: n().height,
                }}
              >
                <Button
                  style={{ cursor: "pointer" }}
                  class={
                    selected() === n().id
                      ? "flex-1 flex-col justify-center rounded-lg border border-foreground bg-muted px-1"
                      : "flex-1 flex-col justify-center rounded-lg border border-border bg-card px-1 hover:bg-muted"
                  }
                  accessibilityLabel={`${t(`network.${n().kind}`)} · ${full(n().id)}`}
                  onPress={() => selected.set(selected() === n().id ? "" : n().id)}
                >
                  <View class="flex-row items-center justify-center gap-1">
                    <If
                      when={n().kind === "relay"}
                      else={
                        <NodeIcon
                          os={names().get(n().id)?.os}
                          fallback={names().get(n().id)?.fallback ?? "Computer"}
                        />
                      }
                    >
                      <Mark icon={GlobeIcon} class="size-4 tint-muted-foreground shrink-0" />
                    </If>
                    <If when={hint(n().id)}>
                      <Text size="xs" tone="muted" class="shrink line-clamp-1">
                        {hint(n().id)}
                      </Text>
                    </If>
                  </View>
                  <Text size="xs" class="self-stretch text-center line-clamp-1">
                    {name(n().id)}
                  </Text>
                </Button>
              </View>
            )}
          </Each>
        </View>
        <View class="flex-row flex-wrap gap-3">
          {(["direct", "through", "registered"] as const).map((style) => (
            <View class="flex-row items-center gap-1 max-w-full">
              <Sample style={style} />
              <Text size="xs" tone="muted" class="shrink">
                {sharedText(legend[style])}
              </Text>
            </View>
          ))}
        </View>
        <If when={selected() && names().has(selected())}>
          <View class="gap-1">
            <If when={!routes().length}>
              <Text size="xs">
                {full(selected())} · {t("network.noRoute")}
              </Text>
            </If>
            <Each of={routes()} key={(r) => r.id}>
              {(r) => (
                <View class="flex-row items-center gap-2">
                  <Sample style={r().style} />
                  <Text size="xs" class="flex-1 min-w-0">
                    {r().ends.map(full).join(" → ")}
                  </Text>
                </View>
              )}
            </Each>
          </View>
        </If>
      </If>
      <If when={layout().idle.length}>
        <View class="gap-2 border-t border-border pt-3">
          <Text size="xs" tone="muted">
            {t("devices.title")} · {t("network.noRoute")}
          </Text>
          <View class="flex-row flex-wrap gap-y-2">
            <Each of={layout().idle} key={(id) => id}>
              {(id) => (
                <View
                  class="flex-row gap-1 pr-2"
                  style={{ width: Math.floor(width() / columns()) }}
                  accessible
                  accessibilityLabel={`${t("network.device")} · ${full(id())}`}
                >
                  <NodeIcon
                    os={names().get(id())?.os}
                    fallback={names().get(id())?.fallback ?? "Browser"}
                  />
                  <View class="flex-1 min-w-0">
                    <Text size="xs" class="line-clamp-1">
                      {name(id())}
                    </Text>
                    <If when={hint(id())}>
                      <Text size="xs" tone="muted">
                        {hint(id())}
                      </Text>
                    </If>
                  </View>
                </View>
              )}
            </Each>
          </View>
        </View>
      </If>
    </View>
  );
}
