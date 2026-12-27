import { Spinner } from "agentui/native";
import {
  Canvas,
  cleanup,
  createMotion,
  effect,
  type MotionSpec,
  Path2D,
  reduceMotion,
  View,
} from "nsh";
import { umbrella } from "./geometry.ts";
import { ink, paper } from "./palette.ts";

export function BrandMark(props: {
  state?: "still" | "wait" | "open";
  size?: number;
  paused?: boolean;
}) {
  const motion = createMotion();
  const spec = (): MotionSpec | undefined =>
    props.state === "wait"
      ? {
          duration: 1200,
          iterations: "infinite",
          keyframes: [
            { offset: 0, rotate: "0deg", easing: "easeInOut" },
            { offset: 7 / 12, rotate: "90deg" },
            { offset: 1, rotate: "90deg" },
          ],
        }
      : props.state === "open"
        ? {
            duration: 400,
            easing: [0.22, 1, 0.36, 1],
            keyframes: [
              { offset: 0, scale: 0.72, rotate: "-22.5deg", opacity: 0 },
              { offset: 2 / 7, opacity: 1 },
              { offset: 1, scale: 1, rotate: "0deg", opacity: 1 },
            ],
          }
        : undefined;
  let previous: string | undefined,
    elapsed = 0,
    started = 0;
  effect(() => {
    const state = props.state ?? "still",
      next = spec(),
      reduced = reduceMotion();
    if (state !== previous || reduced || !next) {
      motion.reset();
      elapsed = 0;
      started = 0;
      previous = state;
    }
    if (props.paused) {
      if (started) elapsed += Date.now() - started;
      started = 0;
      motion.stop();
    } else if (next && !reduced) {
      started = Date.now();
      void motion.play(next, { delay: -elapsed });
    }
  });
  cleanup(() => motion.stop());
  return (
    <If
      when={(props.size ?? 48) >= 20}
      else={
        <If when={props.state === "wait"}>
          <Spinner class="size-3" />
        </If>
      }
    >
      <View style={{ width: props.size ?? 48, height: props.size ?? 48, ...motion.style }}>
        <Canvas
          style={{ width: props.size ?? 48, height: props.size ?? 48 }}
          draw={(cx, { width }) => {
            const small = width < 32;
            const shape = umbrella(11, small ? 1.5 : 3);
            const outline = new Path2D(shape.outline);
            cx.translate(width / 2, width / 2);
            cx.scale(width / (small ? 228 : 240), width / (small ? 228 : 240));
            cx.fillStyle = paper();
            cx.fill(outline);
            cx.fillStyle = ink();
            for (const panel of shape.panels) cx.fill(new Path2D(panel));
            cx.strokeStyle = ink();
            cx.lineWidth = small ? 12 : 7;
            cx.lineJoin = "round";
            cx.stroke(outline);
          }}
        />
      </View>
    </If>
  );
}
