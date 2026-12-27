import { Canvas, type CanvasRenderingContext2D, Path2D, View } from "nsh";
import { agentMark } from "../shared/agent-marks.ts";
import { tuxPath } from "../shared/tux-path.ts";
import { wobble } from "./geometry.ts";
import { brandMotion, springEase } from "./motion.ts";
import { ink, paper } from "./palette.ts";

export type Mood = "looking" | "happy" | "sad" | "asleep";
type Mark = ReturnType<typeof agentMark>;
const canopy =
  "M-52 0 C -50 -30 -26 -42 0 -42 C 26 -42 50 -30 52 0 Q 39 -7 26 0 Q 13 -7 0 0 Q -13 -7 -26 0 Q -39 -7 -52 0Z";

function paintMark(cx: CanvasRenderingContext2D, mark: Mark) {
  for (const [tag, attributes] of mark) {
    const a = attributes as Record<string, string | number>;
    cx.beginPath();
    if (tag === "path") {
      const path = new Path2D(String(a.d));
      if (a.fill && a.fill !== "none") cx.fill(path);
      else cx.stroke(path);
      continue;
    }
    if (tag === "circle") cx.arc(Number(a.cx), Number(a.cy), Number(a.r), 0, Math.PI * 2);
    else if (tag === "ellipse")
      cx.ellipse(Number(a.cx), Number(a.cy), Number(a.rx), Number(a.ry), 0, 0, Math.PI * 2);
    else if (tag === "rect")
      cx.roundRect(Number(a.x), Number(a.y), Number(a.width), Number(a.height), Number(a.rx ?? 0));
    else if (tag === "line") {
      cx.moveTo(Number(a.x1), Number(a.y1));
      cx.lineTo(Number(a.x2), Number(a.y2));
    }
    if (a.fill && a.fill !== "none") cx.fill();
    else cx.stroke();
  }
}

export function Critter(props: {
  id: string;
  mood: Mood;
  size: number;
  umbrella?: boolean;
  icon?: Mark | "tux";
}) {
  const asleep = () => props.mood === "asleep";
  const breathe = brandMotion(() =>
    asleep()
      ? undefined
      : {
          duration: 3200,
          delay: -((props.id.length * 733) % 3200),
          easing: "easeInOut",
          iterations: "infinite",
          keyframes: { scaleX: [1, 1.025, 1], scaleY: [1, 0.975, 1] },
        },
  );
  const look = brandMotion(() =>
    props.mood === "looking"
      ? {
          duration: 1400,
          easing: "easeInOut",
          iterations: "infinite",
          keyframes: [
            { offset: 0, translateX: 0 },
            { offset: 0.2, translateX: 0 },
            { offset: 0.35, translateX: -3 },
            { offset: 0.55, translateX: -3 },
            { offset: 0.7, translateX: 3 },
            { offset: 0.9, translateX: 3 },
            { offset: 1, translateX: 0 },
          ],
        }
      : undefined,
  );
  const dizzy = brandMotion(() =>
    props.mood === "looking"
      ? {
          duration: 700,
          easing: "linear",
          iterations: "infinite",
          keyframes: { rotate: ["0deg", "360deg"] },
        }
      : undefined,
  );
  const sweat = brandMotion(() =>
    props.mood === "sad"
      ? {
          duration: 1200,
          easing: "easeIn",
          iterations: "infinite",
          keyframes: [
            { offset: 0, translateY: 0, opacity: 0 },
            { offset: 0.2, opacity: 1 },
            { offset: 1, translateY: 8, opacity: 0 },
          ],
        }
      : undefined,
  );
  const sleep = [0, 1200].map((delay) =>
    brandMotion(() =>
      asleep()
        ? {
            duration: 2400,
            delay,
            easing: "easeInOut",
            iterations: "infinite",
            keyframes: [
              { offset: 0, opacity: 0, translateX: -3, translateY: 5 },
              { offset: 0.3, opacity: 1 },
              { offset: 0.6, opacity: 1 },
              { offset: 1, opacity: 0, translateX: 4, translateY: -7 },
            ],
          }
        : undefined,
    ),
  );
  const opens = brandMotion(() =>
    props.umbrella
      ? {
          duration: 900,
          easing: springEase,
          keyframes: [
            { offset: 0, scaleX: 0.15, scaleY: 0.6, translateY: 14, opacity: 0 },
            { offset: 0.3, opacity: 1 },
            { offset: 1, scaleX: 1, scaleY: 1, translateY: 0, opacity: 1 },
          ],
        }
      : undefined,
  );
  const sway = brandMotion(() =>
    props.umbrella
      ? {
          duration: 3600,
          delay: 900,
          easing: "easeInOut",
          iterations: "infinite",
          keyframes: [
            { offset: 0, rotate: "0deg" },
            { offset: 0.25, rotate: "-3deg" },
            { offset: 0.75, rotate: "3deg" },
            { offset: 1, rotate: "0deg" },
          ],
        }
      : undefined,
  );
  return (
    <View
      style={{
        width: props.size,
        height: props.size * 1.06,
        transformOrigin: "bottom",
        ...breathe.style,
      }}
    >
      <Canvas
        style={{
          position: "absolute",
          left: -props.size / 2,
          top: -props.size,
          width: props.size * 2,
          height: props.size * 2.5,
        }}
        draw={(cx) => {
          const k = props.size / 96;
          cx.translate(props.size, props.size + 52 * k);
          cx.scale(k, k);
          cx.strokeStyle = ink();
          cx.fillStyle = paper();
          cx.lineCap = "round";
          cx.lineJoin = "round";
          const path = (d: string, width: number, fill?: string) => {
            const p = new Path2D(d);
            if (fill) {
              cx.fillStyle = fill;
              cx.fill(p);
            }
            cx.lineWidth = width;
            cx.stroke(p);
          };
          const circle = (x: number, y: number, r: number, fill: string) => {
            cx.beginPath();
            cx.arc(x, y, r, 0, Math.PI * 2);
            cx.fillStyle = fill;
            cx.fill();
          };
          if (!asleep())
            path(
              props.umbrella
                ? "M-34 6 q -9 4 -6 13 M 34 2 q 10 -8 6 -22"
                : "M-34 6 q -9 4 -6 13 M 34 6 q 9 4 6 13",
              4,
            );
          cx.setLineDash(asleep() ? [6, 7] : []);
          path(
            wobble(
              [
                [-28, 31],
                [-37, 10],
                [-35, -14],
                [-22, -31],
                [0, -36],
                [22, -31],
                [35, -14],
                [37, 10],
                [28, 31],
                [0, 35],
              ],
              props.id.length * 7,
              2,
            ),
            4.5,
            asleep() ? undefined : paper(),
          );
          cx.setLineDash([]);
          if (!asleep()) {
            path("M-16 35 q 5 6 10 0 M 6 35 q 5 6 10 0", 4);
            cx.globalAlpha = 0.55;
            cx.fillStyle = "#E9A99A";
            for (const x of [-21, 21]) {
              cx.beginPath();
              cx.ellipse(x, -2, 5, 3, 0, 0, Math.PI * 2);
              cx.fill();
            }
            cx.globalAlpha = 1;
          }
          if (props.mood === "looking") {
            cx.save();
            cx.translate(look.translateX, 0);
            circle(-10, -9, 3.6, ink());
            circle(10, -9, 3.6, ink());
            path("M-3 -1 q 3 2 6 0", 2.6);
            cx.restore();
            cx.save();
            cx.translate(38, -54);
            cx.rotate(dizzy.rotate.mul(Math.PI / 180));
            cx.translate(-38, 54);
            path("M38 -54 m-8 0 a8 5 0 1 0 16 0 a6 4 0 1 0 -12 0 a3 2 0 1 0 6 0", 2.5);
            cx.restore();
          } else if (props.mood === "happy")
            path("M-14 -8 q 4 -5 8 0 M 6 -8 q 4 -5 8 0 M-5 -1 q 5 5 10 0", 3.2);
          else if (props.mood === "sad") {
            path("M-14 -11 q 4 4 8 1 M 6 -10 q 4 3 8 -1 M-5 3 q 5 -4 10 0", 3.2);
            cx.save();
            cx.translate(0, sweat.translateY);
            cx.globalAlpha = sweat.opacity;
            path("M28 -18 q 4 6 0 9 q -4 -3 0 -9Z", 2, "#9CC3E6");
            cx.restore();
          } else {
            path("M-14 -8 h8 M6 -8 h8", 3);
            sleep.forEach((motion, i) => {
              cx.save();
              cx.translate(motion.translateX, motion.translateY);
              cx.globalAlpha = motion.opacity;
              cx.font = `700 ${i ? 10 : 13}px sans-serif`;
              cx.fillStyle = ink();
              cx.fillText("z", i ? 38 : 30, i ? -56 : -46);
              cx.restore();
            });
          }
          cx.save();
          cx.translate(0, -40);
          cx.rotate((-6 * Math.PI) / 180);
          cx.translate(0, 40);
          const cap =
            props.id === "claude"
              ? "#D97757"
              : props.id === "codex" || props.id === "pi" || props.icon
                ? ink()
                : "#C9962E";
          cx.setLineDash(asleep() ? [5, 6] : []);
          path(
            "M-31 -30 C -33 -54 -18 -66 0 -66 C 18 -66 33 -54 31 -30 Z",
            3.6,
            asleep() ? undefined : cap,
          );
          path(
            "M-34 -30 Q 0 -21 34 -30 Q 35 -24 29 -22 Q 0 -15 -29 -22 Q -35 -24 -34 -30 Z",
            3.2,
            asleep() ? undefined : ink(),
          );
          cx.setLineDash([]);
          if (!asleep()) path("M0 -66 v-4", 4);
          cx.restore();
          cx.save();
          cx.translate(0, -47);
          cx.rotate((-6 * Math.PI) / 180);
          const markSize = props.icon === "tux" ? 22 : 26;
          cx.scale(markSize / 24, markSize / 24);
          cx.translate(-12, -12);
          cx.strokeStyle = cx.fillStyle = asleep()
            ? ink()
            : cap === ink() || props.icon
              ? paper()
              : "#FFFDF8";
          cx.globalAlpha = asleep() ? 0.55 : 1;
          cx.lineWidth = 2.6;
          if (props.icon === "tux") cx.fill(new Path2D(tuxPath));
          else paintMark(cx, props.icon ?? agentMark(props.id));
          cx.restore();
          if (props.umbrella) {
            cx.save();
            cx.translate(40, -20);
            cx.scale(opens.scaleX, opens.scaleY);
            cx.translate(0, opens.translateY);
            cx.rotate(sway.rotate.mul(Math.PI / 180));
            cx.translate(-40, 20);
            cx.globalAlpha = opens.opacity;
            path("M40 -20 L8 -84", 4);
            cx.save();
            cx.translate(8, -84);
            cx.rotate((-26 * Math.PI) / 180);
            path(canopy, 4, paper());
            cx.fillStyle = ink();
            cx.fill(
              new Path2D(
                "M0 -42 C -26 -42 -50 -30 -52 0 Q -39 -7 -26 0 C -25 -20 -14 -36 0 -42Z M0 -42 C6 -32 8 -14 0 0 Q13 -7 26 0 C25 -20 14 -36 0 -42Z",
              ),
            );
            path(canopy, 4);
            path("M0 -42 v-7", 4);
            cx.restore();
            circle(40, -20, 5, paper());
            cx.lineWidth = 3.4;
            cx.stroke();
            cx.restore();
          }
        }}
      />
    </View>
  );
}
