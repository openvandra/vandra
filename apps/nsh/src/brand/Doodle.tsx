import {
  Canvas,
  cleanup,
  createAnimatedValue,
  effect,
  type JSX,
  Path2D,
  reduceMotion,
  View,
} from "nsh";
import { pathLength, roundedRect, umbrella, wobble } from "./geometry.ts";
import { boil, brandMotion, drawTiming, springEase } from "./motion.ts";
import { ink, paper } from "./palette.ts";

function strokeAnimation(path: string, enabled: () => boolean, delay = 0) {
  const length = pathLength(path);
  const dash = createAnimatedValue(0),
    fill = createAnimatedValue(1);
  effect(() => {
    const animate = enabled() && !reduceMotion();
    void dash.stop();
    void fill.stop();
    dash.set(animate ? length : 0);
    fill.set(animate ? 0 : 1);
    if (animate) {
      void dash.timing(0, drawTiming);
      void fill.timing(1, { duration: 260, delay, easing: "easeOut" });
    }
  });
  cleanup(() => {
    void dash.stop();
    void fill.stop();
  });
  return { length, dash, fill };
}

export function DrawnMark(props: { size: number; drawn: boolean }) {
  return (
    <View style={{ width: props.size, height: props.size }}>
      {[11, 23, 37].map((seed, i) => {
        const shape = umbrella(seed),
          outline = new Path2D(shape.outline);
        const animation = strokeAnimation(shape.outline, () => true);
        const layer = boil(i, () => props.drawn);
        return (
          <View
            style={{ position: "absolute", top: 0, left: 0, right: 0, bottom: 0, ...layer.style }}
          >
            <Canvas
              style={{ width: props.size, height: props.size }}
              draw={(cx, { width }) => {
                cx.translate(width / 2, width / 2);
                cx.scale(width / 250, width / 250);
                if (props.drawn) {
                  cx.globalAlpha = animation.fill;
                  cx.fillStyle = paper();
                  cx.fill(outline);
                  cx.fillStyle = ink();
                  for (const panel of shape.panels) cx.fill(new Path2D(panel));
                }
                cx.globalAlpha = 1;
                cx.strokeStyle = ink();
                cx.lineWidth = 9;
                cx.lineCap = "round";
                cx.lineJoin = "round";
                cx.setLineDash([animation.length, animation.length]);
                cx.lineDashOffset = animation.dash;
                cx.stroke(outline);
              }}
            />
          </View>
        );
      })}
    </View>
  );
}

export function DoodleBox(props: {
  width: number;
  height: number;
  radius?: number;
  seed?: number;
  draw?: boolean;
  boil?: boolean;
  children?: JSX.Element;
}) {
  return (
    <View
      style={{
        width: props.width,
        height: props.height,
        alignItems: "center",
        justifyContent: "center",
      }}
    >
      {[0, 13, 29].map((offset, i) => {
        const path = wobble(
          roundedRect(props.width - 6, props.height - 6, props.radius ?? 18),
          (props.seed ?? 5) + offset,
          2.5,
        );
        const outline = new Path2D(path),
          animation = strokeAnimation(path, () => !!props.draw, 450);
        const layer = boil(i, () => !!props.boil);
        return (
          <View
            style={{ position: "absolute", top: 0, left: 0, right: 0, bottom: 0, ...layer.style }}
          >
            <Canvas
              style={{ width: props.width, height: props.height }}
              draw={(cx, { width, height }) => {
                cx.translate(width / 2, height / 2);
                cx.globalAlpha = animation.fill;
                cx.fillStyle = paper();
                cx.fill(outline);
                cx.globalAlpha = 1;
                cx.strokeStyle = ink();
                cx.lineWidth = 3.5;
                cx.lineJoin = "round";
                cx.setLineDash([animation.length, animation.length]);
                cx.lineDashOffset = animation.dash;
                cx.stroke(outline);
              }}
            />
          </View>
        );
      })}
      {props.children}
    </View>
  );
}

export function InkDots(props: { label?: string } = {}) {
  return (
    <View accessibilityLabel={props.label} style={{ width: 44, height: 20 }}>
      {[0, 1, 2].map((i) => {
        const motion = brandMotion(() => ({
          duration: 900,
          delay: i * 150,
          iterations: "infinite",
          easing: "easeInOut",
          keyframes: [
            { offset: 0, translateY: 0 },
            { offset: 0.3, translateY: -6 },
            { offset: 0.6, translateY: 0 },
            { offset: 1, translateY: 0 },
          ],
        }));
        const path = new Path2D(wobble(roundedRect(8, 8, 4, 3), i + 4, 1));
        return (
          <View
            style={{
              position: "absolute",
              left: 4 + i * 13,
              top: 7,
              width: 10,
              height: 10,
              ...motion.style,
            }}
          >
            <Canvas
              style={{ width: 10, height: 10 }}
              draw={(cx) => {
                cx.translate(5, 5);
                cx.fillStyle = ink();
                cx.fill(path);
              }}
            />
          </View>
        );
      })}
    </View>
  );
}

export function StepDots(props: { at: number; of?: number }) {
  return (
    <View style={{ flexDirection: "row", gap: 12 }}>
      {Array.from({ length: props.of ?? 3 }, (_, i) => {
        const motion = brandMotion(() =>
          props.at === i
            ? { duration: 520, delay: 150, easing: springEase, keyframes: { scale: [0.2, 1] } }
            : undefined,
        );
        const path = new Path2D(wobble(roundedRect(12, 12, 6, 3), i + 2, 1.2));
        return (
          <View style={{ width: 14, height: 14, ...motion.style }}>
            <Canvas
              style={{ width: 14, height: 14 }}
              draw={(cx) => {
                cx.translate(7, 7);
                cx.scale(14 / 16, 14 / 16);
                cx.fillStyle = i <= props.at ? ink() : "transparent";
                cx.fill(path);
                cx.strokeStyle = ink();
                cx.lineWidth = 2;
                cx.stroke(path);
              }}
            />
          </View>
        );
      })}
    </View>
  );
}

export function Tie(props: { width: number; tied: boolean; live?: boolean }) {
  const curve = `M6 6 C ${props.width * 0.3} 2 ${props.width * 0.7} 10 ${props.width - 6} 6`;
  const animation = strokeAnimation(curve, () => props.tied),
    march = createAnimatedValue(0);
  effect(() => {
    void march.stop();
    march.set(0);
    if (!props.tied && props.live && !reduceMotion())
      void march.keyframes([0, -11], { duration: 600, easing: "linear", iterations: "infinite" });
  });
  cleanup(() => {
    void march.stop();
  });
  return (
    <Canvas
      style={{ width: props.width, height: 12 }}
      draw={(cx) => {
        cx.strokeStyle = ink();
        cx.lineWidth = 3;
        cx.lineCap = "round";
        cx.setLineDash(props.tied ? [animation.length, animation.length] : [2, 9]);
        cx.lineDashOffset = props.tied ? animation.dash : march;
        cx.stroke(new Path2D(props.tied ? curve : `M6 6 H${props.width - 6}`));
      }}
    />
  );
}
