import { cleanup, createMotion, Easing, effect, type MotionSpec, reduceMotion } from "nsh";

export const drawTiming = {
  duration: 700,
  easing: [0.65, 0, 0.35, 1] as [number, number, number, number],
};
export const springEase: [number, number, number, number] = [0.34, 1.56, 0.64, 1];

export function brandMotion(spec: () => MotionSpec | undefined, opacity = 1) {
  const motion = createMotion({ initial: { opacity } });
  effect(() => {
    const next = spec();
    motion.reset();
    motion.opacity.set(opacity);
    if (next && !reduceMotion()) void motion.play(next);
  });
  cleanup(() => motion.stop());
  return motion;
}

export function boil(take: number, enabled: () => boolean) {
  return brandMotion(
    () =>
      enabled()
        ? {
            duration: 360,
            iterations: "infinite",
            keyframes: [
              { offset: 0, opacity: take === 0 ? 1 : 0, easing: Easing.steps(1) },
              { offset: 0.333, opacity: take === 1 ? 1 : 0, easing: Easing.steps(1) },
              { offset: 0.666, opacity: take === 2 ? 1 : 0, easing: Easing.steps(1) },
              { offset: 1, opacity: take === 0 ? 1 : 0 },
            ],
          }
        : undefined,
    take === 0 ? 1 : 0,
  );
}
