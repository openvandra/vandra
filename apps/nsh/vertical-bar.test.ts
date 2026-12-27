import { expect, open, test } from "nsh/test";
import sent from "./test/bar-shows.json";

type Shows = Record<string, unknown> | null | undefined;

// The app beside a bar: what the bar says is given here, and what it is told to
// show is kept.
async function beside(page = "./HomeProbe.tsx", [width, height] = [466, 678]) {
  const said: string[] = [JSON.stringify({ edge: "trailing" })];
  const shown: Shows[] = [];
  const app = await open(page, {
    platform: "ios",
    width,
    height,
    modules: {
      "vandra-mobile": {
        "ShellBar.start": () => true,
        "ShellBar.show": (state: string) => {
          shown.push(JSON.parse(state));
        },
        "ShellBar.next": () => said.shift() ?? null,
      },
    },
  });
  // A tap is on the bar as it was last told to show, unless it says another.
  const say = (event: object) => said.push(JSON.stringify({ turn: shown.at(-1)?.turn, ...event }));
  const until = async (what: string, holds: (shows: Shows) => boolean) => {
    try {
      await app.waitUntil(() => holds(shown.at(-1)));
    } catch (cause) {
      const { menu: _, ...last } = shown.at(-1) ?? {};
      throw new Error(`${what}: the bar shows ${JSON.stringify(last)}; ${cause}`);
    }
  };
  await until("at first", (shows) => shows?.area === "projects");
  return { app, say, until, shows: () => shown.at(-1) };
}

test("the bar's buttons drive the pages, and light where they are", async () => {
  const { say, until, shows } = await beside();
  // test/bar-shows.swift reads the same file as the bar does.
  expect(shows()).toEqual(sent);

  // The list opens where it is, and a second tap puts it away.
  say({ tap: "projects" });
  await until("the list opens", (shows) => shows?.projects === true);
  say({ tap: "projects" });
  await until("the list closes", (shows) => shows?.projects === false);

  // From an area, projects goes back to the machine's page; back returns.
  say({ tap: "usage" });
  await until("usage", (shows) => shows?.area === "usage");
  say({ tap: "projects" });
  await until("projects again", (shows) => shows?.area === "projects");
  expect(shows()?.projects).toBe(false);
  say({ tap: "back" });
  await until("back", (shows) => shows?.area === "usage" && shows.forward === true);

  say({ menu: "scheme.dark" });
  await until("dark", (shows) => shows?.scheme === "dark");
  say({ menu: "providers" });
  await until("providers", (shows) => shows?.area === "providers");
  say({ menu: "scheme.light" });
  await until("light", (shows) => shows?.scheme === "light");
  say({ tap: "back" });
  await until("back from providers", (shows) => shows?.area === "usage");
});

test("the open list goes as the bar goes to a page", async () => {
  const { say, until } = await beside();
  const leaves = async (event: object, area: string) => {
    say({ tap: "projects" });
    await until("the list opens", (shows) => shows?.projects === true);
    say(event);
    await until(`${JSON.stringify(event)} without the list`, (shows) => {
      return shows?.area === area && shows.projects === false;
    });
  };
  await leaves({ tap: "settings" }, "settings");
  // From an area the button goes home first, where the list is its own.
  say({ tap: "projects" });
  await until("home", (shows) => shows?.area === "projects");
  await leaves({ menu: "providers" }, "providers");
  say({ tap: "projects" });
  await until("home again", (shows) => shows?.area === "projects");
  await leaves({ tap: "back" }, "providers");
  say({ tap: "projects" });
  await until("home once more", (shows) => shows?.area === "projects");
  await leaves({ tap: "panel" }, "projects");
});

test("another Network has the bar once it is open, and none of the last one's taps", async () => {
  const { app, say, until, shows } = await beside("./BarNetworksProbe.tsx");
  const turn = shows()?.turn;
  say({ tap: "settings" });
  await until("settings", (shows) => shows?.area === "settings");
  await app.waitFor("role:button[Add Network]");
  await app.press("role:button[Add Network]");
  await until("away while it is restored", (shows) => shows === null);
  say({ tap: "usage", turn });
  await until("the other Network", (shows) => shows?.area === "projects");
  say({ tap: "network", turn });
  say({ menu: "providers", turn });
  say({ menu: "scheme.dark" });
  await until("dark", (shows) => shows?.scheme === "dark");
  expect(shows()?.area).toBe("projects");
  expect(shows()?.back).toBe(false);
});

// The outer screen, where the list is over the page, and the inner one, where it
// is docked beside it.
for (const [screen, size, over] of [
  ["closed", [466, 678], true],
  ["open", [951, 669], false],
] as const)
  test(`a phone ${screen} keeps the message, and where it starts, as the bar leaves the page`, async () => {
    const { app, say, until } = await beside("./DraftPlaceProbe.tsx", [...size]);
    const editor = "id:message:editor";
    const list = (open: boolean) =>
      until(`the list ${open ? "opens" : "closes"}`, (shows) => shows?.projects === open);
    const startNew = async () => {
      const create = "role:button[New conversation]";
      if (over) {
        say({ tap: "projects" });
        await list(true);
        // The bar reports the open request before the sheet has slid into view.
        await app.waitUntil(() => {
          const button = app.layout(create);
          return !!button?.width && button.x >= 0 && button.x + button.width <= size[0];
        });
      }
      await app.press(create);
      await app.waitFor("What should we work on?");
      if (over) await list(false);
    };
    // Where it starts and what sends it, both whole on the screen and apart.
    const inSight = async () => {
      await app.waitFor("id:start-place");
      await app.waitFor("role:button[Send]");
      await app.waitUntil(() => {
        const place = app.layout("id:start-place");
        const send = app.layout("role:button[Send]");
        if (!place?.height || !send?.width) return false;
        const inside = [place, send].every(
          (at) =>
            at.x >= 0 && at.y >= 0 && at.x + at.width <= size[0] && at.y + at.height <= size[1],
        );
        return inside && place.y + place.height <= send.y;
      });
    };

    await startNew();
    await app.type(editor, "Synthetic message");
    await app.press("label:Options");
    await app.press("role:button[Project: No project]");
    // By its path: the docked list has a "site" too.
    await app.press("/laptop/site");
    await app.waitFor("Starts in /laptop/site on laptop");
    await inSight();

    // With a project the button goes to its page, as on web; the draft stays.
    say({ tap: "projects" });
    await app.waitUntil(() => app.count("id:start-place") === 0);
    say({ tap: "usage" });
    await until("usage", (shows) => shows?.area === "usage");
    say({ tap: "projects" });
    await until("home", (shows) => shows?.area === "projects");
    await startNew();
    await app.waitFor("Starts in /laptop/site on laptop");
    expect(await app.value(editor)).toBe("Synthetic message");
    await inSight();
    await app.press("role:button[Send]");
    await app.waitUntil(() => !!app.storage().sent);
    expect(app.storage().sent).toBe("Synthetic message");
    expect(app.storage().created).toBe('{"node":"laptop","path":"/laptop/site"}');
  });

test("what the bar says is read only as known", async () => {
  const { say, until } = await beside();
  say({ tap: "erase" });
  say({ menu: "nothing" });
  say({ tap: "settings" });
  await until("settings", (shows) => shows?.area === "settings");
});
