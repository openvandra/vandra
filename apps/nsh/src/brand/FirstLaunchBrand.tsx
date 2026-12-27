import { colorScheme, Image, View } from "nsh";
import reversed from "./assets/wordmark-reversed.svg";
import wordmark from "./assets/wordmark-warm-black.svg";
import { DrawnMark } from "./Doodle.tsx";
import { brandMotion } from "./motion.ts";

export function FirstLaunchBrand(props: { busy: boolean }) {
  const turning = brandMotion(() =>
    props.busy
      ? {
          duration: 4000,
          easing: "linear",
          iterations: "infinite",
          keyframes: { rotate: ["0deg", "360deg"] },
        }
      : undefined,
  );
  const sharp = brandMotion(() => ({
    duration: 600,
    delay: 550,
    easing: [0.16, 1, 0.3, 1],
    keyframes: { opacity: [0, 1], translateY: [6, 0] },
  }));
  const ghost = brandMotion(
    () => ({
      duration: 600,
      delay: 550,
      easing: [0.16, 1, 0.3, 1],
      keyframes: { opacity: [1, 0], translateY: [6, 0] },
    }),
    0,
  );
  return (
    <View style={{ alignItems: "center", gap: 16 }}>
      <View style={turning.style}>
        <DrawnMark size={128} drawn />
      </View>
      <View style={{ width: (186 / 51) * 40, height: 40 }}>
        {/* macOS ignores blur filters: fading offset copies approximate the web's tick. */}
        <View style={{ position: "absolute", top: 0, left: 0, ...ghost.style }}>
          {(
            [
              [-1.5, 0],
              [1.5, 0],
              [0, -1.5],
              [0, 1.5],
            ] as const
          ).map(([x, y]) => (
            <Image
              src={colorScheme() === "dark" ? reversed : wordmark}
              style={{
                position: "absolute",
                left: x,
                top: y,
                width: (186 / 51) * 40,
                height: 40,
                opacity: 0.3,
              }}
            />
          ))}
        </View>
        <View style={sharp.style}>
          <Image
            accessibilityLabel="Vandra"
            src={colorScheme() === "dark" ? reversed : wordmark}
            style={{ width: (186 / 51) * 40, height: 40 }}
          />
        </View>
      </View>
    </View>
  );
}
