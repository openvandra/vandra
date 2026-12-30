import { expect, open, test } from "nsh/test";

test("fifty different presses hold the viewport while turns finish", async () => {
  const app = await open("./SidebarOrderProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 740,
  });
  const list = "id:sidebar-conversations";
  await app.waitFor("text:Route 5");
  await app.hover("text:Route 5");
  await app.wait(200);

  const routes = () =>
    app
      .texts()
      .filter((t) => /^Route \d+$/.test(t))
      .map((t) => Number(t.slice(6)));
  const title = (id: number) => "text:Route " + id;
  const viewport = () => {
    const box = app.layout(list)!;
    return routes().filter((id) => {
      const b = app.layout(title(id));
      return b && !b.hidden && b.y >= box.y + 3 && b.y + b.height <= box.y + box.height - 3;
    });
  };
  // A layout query is a round trip to the Mac window. Measure the viewport
  // once per scroll, then read all titles in reading order and check the
  // top, pressed and bottom coordinates on both sides of every press.
  let visible = viewport();
  const frame = (id: number) => {
    const order = routes().filter((i) => visible.includes(i));
    const anchors = [visible[0]!, id, visible[visible.length - 1]!];
    return (
      order.join(",") + " / " + anchors.map((i) => i + "@" + app.layout(title(i))?.y).join(",")
    );
  };
  const seen = new Set<number>();
  const next = () => visible.find((i) => i >= 5 && i < 90 && !seen.has(i));
  let jumps = 0;
  let scrolls = 0;
  let waiting = false;
  for (let n = 1; n <= 50; n++) {
    let pick = next();
    while (pick === undefined && scrolls < 12) {
      scrolls++;
      await app.scroll(list, 360);
      await app.wait(220);
      visible = viewport();
      pick = next();
    }
    if (pick === undefined) throw new Error("No new visible route at " + n + ": " + visible);
    seen.add(pick);
    await app.hover(title(pick));
    const before = frame(pick);
    await app.press(title(pick));
    await app.waitUntil(() => JSON.parse(app.storage().frame || "{}").n === n);
    await app.wait(60);
    const after = frame(pick);
    const event = JSON.parse(app.storage().frame!);
    console.log("ORDER", JSON.stringify({ ...event, before, after }));
    expect(event.id).toBe(String(pick));
    if (n === 5) waiting = app.count("role:button[Route 5 Needs you]") === 1;
    if (before !== after) jumps++;
  }
  console.log("SUMMARY", seen.size, jumps, scrolls, waiting);
  await app.scroll(list, -5000);
  await app.hover("id:outside");
  await app.wait(700);
  const existing = viewport();
  console.log("RELEASE", existing.join(","));
  expect(seen.size).toBe(50);
  expect(jumps).toBe(0);
  expect(waiting).toBe(true);
  expect(existing.slice(0, 10)).toEqual([90, 91, 92, 93, 94, 95, 96, 97, 98, 99]);

  const add = "role:button[New conversation]";
  await app.hover(add);
  await app.press(add);
  const fresh = "id:sidebar-title:fresh";
  await app.waitFor("text:New route");
  await app.waitFor(fresh);
  const y = app.layout(fresh)!.y;
  expect(y).toBe(app.layout("text:New route")!.y);
  const inserted = viewport();
  console.log("CREATED", y, inserted.join(","));
  expect(y < app.layout(title(inserted[0]!))!.y).toBe(true);
  expect(inserted).toEqual(existing.slice(0, inserted.length));
  await app.press("id:confirm");
  await app.waitFor("text:City route");
  const confirmed = viewport();
  console.log("CONFIRMED", app.layout(fresh)!.y, confirmed.join(","));
  expect(app.layout(fresh)!.y).toBe(y);
  expect(app.layout("text:City route")!.y).toBe(y);
  expect(confirmed).toEqual(inserted);
}, 120000);
