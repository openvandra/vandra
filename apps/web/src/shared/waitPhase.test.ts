import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WaitPhaseController } from "./waitPhase.ts";

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

function watch(delay = 300) {
  const motion = new WaitPhaseController(delay);
  const phases: string[] = [];
  motion.subscribe(() => phases.push(motion.snapshot()));
  return { motion, phases };
}

describe("Vandra wait timing", () => {
  it("never flashes a mark or an open for a 100 ms operation", () => {
    const { motion, phases } = watch();
    motion.update("pending");
    vi.advanceTimersByTime(100);
    motion.update("success");
    vi.runAllTimers();
    expect(motion.snapshot()).toBe("ready");
    expect(phases).not.toContain("wait");
    expect(phases).not.toContain("open");
  });

  it("holds a visible wait for 300 ms, opens for 400, then reveals for 150", () => {
    const { motion } = watch();
    motion.update("pending");
    vi.advanceTimersByTime(299);
    expect(motion.snapshot()).toBe("hidden");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("wait");
    vi.advanceTimersByTime(100);
    motion.update("success");
    vi.advanceTimersByTime(199);
    expect(motion.snapshot()).toBe("wait");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("open");
    vi.advanceTimersByTime(399);
    expect(motion.snapshot()).toBe("open");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("reveal");
    vi.advanceTimersByTime(149);
    expect(motion.snapshot()).toBe("reveal");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("ready");
  });

  it("exits a failed wait immediately without opening or waiting out the minimum", () => {
    const { motion, phases } = watch();
    motion.update("pending");
    vi.advanceTimersByTime(350);
    motion.update("failure");
    expect(motion.snapshot()).toBe("exiting");
    vi.advanceTimersByTime(149);
    expect(motion.snapshot()).toBe("exiting");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("failed");
    vi.runAllTimers();
    expect(phases).not.toContain("open");
  });

  it("skips the minimum, open, hold and fades with reduced motion", () => {
    const { motion, phases } = watch();
    motion.update("pending", true);
    vi.advanceTimersByTime(300);
    expect(motion.snapshot()).toBe("wait");
    motion.update("success", true);
    expect(motion.snapshot()).toBe("ready");
    motion.update("pending", true);
    vi.advanceTimersByTime(300);
    motion.update("failure", true);
    expect(motion.snapshot()).toBe("failed");
    expect(phases).not.toContain("open");
    expect(phases).not.toContain("exiting");
    expect(phases).not.toContain("reveal");
  });

  it("hides a first connection until it opens, then keeps content through reconnects", () => {
    const { motion } = watch(1000);
    expect(motion.contentVisible).toBe(false);
    motion.update("pending");
    vi.advanceTimersByTime(999);
    expect(motion.snapshot()).toBe("hidden");
    expect(motion.contentVisible).toBe(false);
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("wait");
    expect(motion.contentVisible).toBe(false);
    motion.update("success");
    vi.advanceTimersByTime(300);
    expect(motion.snapshot()).toBe("open");
    expect(motion.contentVisible).toBe(false);
    vi.advanceTimersByTime(400);
    expect(motion.snapshot()).toBe("reveal");
    expect(motion.contentVisible).toBe(true);
    vi.advanceTimersByTime(150);
    motion.update("pending");
    vi.advanceTimersByTime(5000);
    expect(motion.snapshot()).toBe("ready");
    expect(motion.contentVisible).toBe(true);
    motion.update("failure");
    expect(motion.contentVisible).toBe(false);
  });

  it("reveals a fast first connection only after success without flashing a mark", () => {
    const { motion, phases } = watch(1000);
    motion.update("pending");
    vi.advanceTimersByTime(100);
    expect(motion.contentVisible).toBe(false);
    motion.update("success");
    expect(motion.contentVisible).toBe(true);
    vi.runAllTimers();
    expect(phases).not.toContain("wait");
    expect(phases).not.toContain("open");
  });

  it("waits for first mirror sync even after transport connects, then preserves reconnect grace", () => {
    const { motion } = watch(1000);
    motion.update("pending", false, false);
    vi.advanceTimersByTime(400);
    motion.update("success", false, false);
    vi.advanceTimersByTime(599);
    expect(motion.snapshot()).toBe("hidden");
    expect(motion.contentVisible).toBe(false);
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("wait");
    motion.update("success", false, false);
    vi.advanceTimersByTime(600);
    expect(motion.snapshot()).toBe("wait");
    expect(motion.contentVisible).toBe(false);
    motion.update("success", false, true);
    vi.advanceTimersByTime(0);
    expect(motion.snapshot()).toBe("open");
    expect(motion.contentVisible).toBe(false);
    vi.advanceTimersByTime(850);
    expect(motion.contentVisible).toBe(true);
    motion.update("pending", false, false);
    vi.advanceTimersByTime(999);
    expect(motion.contentVisible).toBe(true);
    motion.update("success", false, false);
    vi.runAllTimers();
    expect(motion.snapshot()).toBe("ready");
    expect(motion.contentVisible).toBe(true);
  });

  it("reveals a fast first sync without flashing a mark", () => {
    const { motion, phases } = watch(1000);
    motion.update("success", false, false);
    vi.advanceTimersByTime(500);
    expect(motion.contentVisible).toBe(false);
    motion.update("success", false, true);
    vi.runAllTimers();
    expect(motion.contentVisible).toBe(true);
    expect(phases).not.toContain("wait");
    expect(phases).not.toContain("open");
  });

  it("cancels stale success timers when a connection drops during open", () => {
    const { motion } = watch(1000);
    motion.update("pending");
    vi.advanceTimersByTime(999);
    expect(motion.snapshot()).toBe("hidden");
    vi.advanceTimersByTime(601);
    motion.update("success");
    vi.advanceTimersByTime(0);
    expect(motion.snapshot()).toBe("open");
    motion.update("pending");
    vi.advanceTimersByTime(999);
    expect(motion.snapshot()).toBe("hidden");
    vi.advanceTimersByTime(1);
    expect(motion.snapshot()).toBe("wait");
  });

  it("settles instantly when reduced motion is enabled during an open", () => {
    const { motion } = watch();
    motion.update("pending");
    vi.advanceTimersByTime(1000);
    motion.update("success");
    vi.advanceTimersByTime(0);
    expect(motion.snapshot()).toBe("open");
    motion.update("success", true);
    expect(motion.snapshot()).toBe("ready");
    vi.runAllTimers();
    expect(motion.snapshot()).toBe("ready");
  });

  it("cleans up timers and can restart after a Strict Mode effect cleanup", () => {
    const { motion } = watch();
    motion.update("pending");
    motion.dispose();
    vi.runAllTimers();
    expect(motion.snapshot()).toBe("hidden");
    motion.update("pending");
    vi.advanceTimersByTime(300);
    expect(motion.snapshot()).toBe("wait");
  });
});
