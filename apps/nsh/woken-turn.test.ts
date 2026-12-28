import { expect, open, test } from "nsh/test";

const stepButtons = [
  "unended",
  "state",
  "record",
  "work",
  "answer",
  "end",
  "empty",
  "idle",
  "history",
] as const;

const normalizeSpace = (text: string) => text.replace(/\s+/g, " ");
const firstEndedTime = normalizeSpace(
  new Date(5000).toLocaleTimeString("en", {
    hour: "numeric",
    minute: "2-digit",
  }),
);
const secondEndedTime = normalizeSpace(
  new Date(8000).toLocaleTimeString("en", {
    hour: "numeric",
    minute: "2-digit",
  }),
);

async function follow(steps: readonly string[]) {
  const app = await open("./WokenTurnProbe.tsx", { platform: "macos", width: 800, height: 700 });
  const answer = "text:FIRST ANSWER stays on screen.";
  await app.waitFor(answer);
  const shows = (text: string) => app.texts().some((line) => line.includes(text));
  const worked = () => app.texts().filter((line) => line.includes("Worked for")).length;
  const infoFormats = () => Number(app.storage()["info-formats"] ?? "0");
  await app.wait(250);
  const y = () => app.layout(answer)?.y ?? Number.NaN;
  const top = y();
  expect(worked()).toBe(1);
  expect(shows("c1.ts")).toBe(false);
  expect(infoFormats()).toBe(1);
  let hasFirstEnd = true;
  let running = false;
  let hasWork = false;
  let hasAnswer = false;
  let hasSecondEnd = false;
  let hasEmpty = false;
  let expectedFormats = 1;
  for (const step of steps) {
    if (step === "unended") hasFirstEnd = false;
    else if (step === "state") running = true;
    else if (step === "record") {
      if (!hasFirstEnd) expectedFormats++;
      hasFirstEnd = true;
    } else if (step === "work") hasWork = true;
    else if (step === "answer") hasAnswer = true;
    else if (step === "empty") hasEmpty = true;
    else if (step === "idle") running = false;
    else if (step === "history" && hasAnswer) {
      hasSecondEnd = true;
      expectedFormats++;
    }
    await app.press(`id:${step}`);
    for (const wait of [16, 60, 300]) {
      await app.wait(wait);
      const texts = app.texts();
      // The finished turn's work neither opens nor joins the new one.
      expect([step, shows("FIRST ANSWER"), shows("c1.ts")]).toEqual([step, true, false]);
      expect(Math.abs(y() - top)).toBeLessThanOrEqual(1);
      // Every step button and the first prompt stay present.
      for (const name of stepButtons) {
        expect([step, name, app.count(`id:${name}`)]).toEqual([step, name, 1]);
      }
      expect([step, shows("What did you find?")]).toEqual([step, true]);
      // First turn header and footer info stay intact while its end time is known.
      if (hasFirstEnd) {
        expect([
          step,
          texts.includes("Worked for 4s"),
          texts.includes("4s"),
          texts.includes(" · "),
          texts.some((line) => normalizeSpace(line) === firstEndedTime),
        ]).toEqual([step, true, true, true, true]);
      } else {
        expect([step, texts.includes("Worked")]).toEqual([step, true]);
      }
      // Second turn's own content and copy buttons match the current step.
      if (hasWork && !hasAnswer) expect([step, shows("Reading c2.ts")]).toEqual([step, true]);
      if (hasAnswer) expect([step, shows("SECOND ANSWER arrived later.")]).toEqual([step, true]);
      if (running && !hasEmpty) expect([step, texts.includes("Working")]).toEqual([step, true]);
      const expectedCopies = hasAnswer && !running ? 2 : 1;
      expect([step, app.count("role:button[Copy]")]).toEqual([step, expectedCopies]);
      if (hasSecondEnd) {
        expect([
          step,
          worked(),
          texts.includes("Worked for 3s"),
          texts.includes("3s"),
          texts.filter((line) => line === " · ").length,
          texts.some((line) => normalizeSpace(line) === secondEndedTime),
        ]).toEqual([step, 2, true, true, 2, true]);
      }
    }
    // Unchanged footer info must not rebuild AgentTurnInfo's children_each rows
    // (which hit "a kept row is gone" on double updates like `state`).
    expect([step, infoFormats()]).toEqual([step, expectedFormats]);
  }
  return { shows, worked };
}

test("an answer stays shown while and after the agent begins a turn on its own", async () => {
  const { shows, worked } = await follow([
    "state",
    "record",
    "work",
    "answer",
    "end",
    "idle",
    "history",
  ]);
  expect(shows("SECOND ANSWER")).toBe(true);
  expect(worked()).toBe(2);
});

// The parts of a new turn do not come in one order.
for (const first of [
  ["state", "work", "record"],
  ["work", "state", "record"],
  ["unended", "state", "record", "work"],
  ["unended", "state", "work", "record"],
])
  test(`an answer stays shown when a turn arrives as ${first.join(", ")}`, async () => {
    const { shows, worked } = await follow([...first, "answer", "end", "idle", "history"]);
    expect(shows("SECOND ANSWER")).toBe(true);
    expect(worked()).toBe(2);
  });

test("an answer stays shown when the new turn ends with nothing", async () => {
  const { worked } = await follow(["state", "record", "empty", "idle"]);
  expect(worked()).toBe(1);
});
