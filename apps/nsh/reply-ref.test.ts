import { expect, open, test } from "nsh/test";

const sessionA = "fausukzmfuxc6mbrgiztinjwg4";
const sessionB = "gbsukzmfuxc6mbrgiztinjwg4a";

test("completed replies render vandra-ref chips and keep code and malformed text", async () => {
  const app = await open("./ReplyRefProbe.tsx", { platform: "macos", width: 1000, height: 1100 });
  await app.waitFor("NoteRef");
  const joined = app.texts().join("\n");

  // Valid tags render only their decoded titles without leaking attributes.
  expect(joined).toContain('Plan "alpha" & <beta> | ok');
  expect(joined).toContain("会话甲");
  expect(joined).toContain("会话乙");
  expect(joined).toContain("ListRef");
  expect(joined).toContain("Table a|b");
  expect(joined).toContain("NoteRef");
  expect(joined).not.toContain('agent="agy-acp"');
  expect(joined).not.toContain('project="acme"');
  expect(joined).not.toContain('node="desk"');

  // Inline code, fenced code, and unclosed tags stay literal.
  expect(joined).toContain('title="InInlineCode"/>');
  expect(joined).toContain('title="InFenceCode"/>');
  expect(joined).toContain('title="UnclosedBroken');

  // Every valid session ref chip is clickable and routes only to its session.
  let visits = 0;
  for (const [query, target] of [
    ["text:/Plan/", sessionA],
    ["text:会话甲", sessionA],
    ["text:会话乙", sessionB],
    ["text:ListRef", sessionA],
    ["text:Table a|b", sessionB],
    ["text:NoteRef", sessionA],
  ] as const) {
    await app.press(query);
    expect(app.storage()["reply-visit"]).toBe(`${++visits}/${target}`);
  }

  // Tags in code spans, code fences, and malformed tags must not be pressable.
  const pressable: string[] = [];
  for (const label of ["InInlineCode", "InFenceCode", "UnclosedBroken"]) {
    try {
      await app.press(`text:/${label}/`);
      pressable.push(label);
    } catch (error) {
      expect(String(error)).toContain("no pressable view");
    }
  }
  expect(pressable).toEqual([]);
  expect(app.storage()["reply-visit"]).toBe(`${visits}/${sessionA}`);
});

test("streaming replies hold incomplete tags until closed and keep unclosed text", async () => {
  const app = await open("./ReplyRefProbe.tsx", { platform: "macos", width: 1000, height: 900 });
  await app.press("id:mode-streaming");
  await app.waitFor("Ready:");

  // Chunks 1..4 send an unfinished <vandra-ref .../>: never leak half a tag.
  for (let i = 0; i < 4; i++) {
    await app.press("id:stream-next");
    await app.wait(60);
    const text = app.texts().join(" ");
    expect(text).not.toContain("<vandra-");
    expect(text).not.toContain("vandra://");
    expect(text).not.toContain("StreamedChip");
  }

  // Chunk 5 closes the first tag and starts an unclosed tag in a table row.
  await app.press("id:stream-next");
  await app.waitFor("StreamedChip");
  const mid = app.texts().join(" ");
  expect(mid).not.toContain("<vandra-");
  expect(mid).not.toContain("TableUnclosed");
  await app.press("text:StreamedChip");
  expect(app.storage()["reply-visit"]).toBe(`1/${sessionA}`);

  // Ending the stream releases the unfinished text to Markdown.
  await app.press("id:stream-next");
  await app.waitUntil(() => app.texts().join(" ").includes('title="TableUnclosed'), {
    timeout: 3000,
  });
  expect(app.texts().join(" ")).toContain('<vandra-ref uri="');
});

test("untrusted titles stay literal and non-session or permission links stay inert", async () => {
  const app = await open("./ReplyRefProbe.tsx", { platform: "macos", width: 1000, height: 900 });
  await app.press("id:mode-security");
  await app.waitFor("text:/PermSession/");

  const joined = app.texts().join("\n");
  expect(joined).toContain("[Injected](https://evil.test) **bold**");
  for (const tag of ["InviteTag", "FragTag", "AppTag"]) expect(joined).toContain(`title="${tag}"`);
  expect(joined).not.toContain('title="PermTag"');

  const pressable: string[] = [];
  for (const label of [
    "InviteTag",
    "TwinTag",
    "FragTag",
    "AppTag",
    "JsTag",
    "SpoofTag",
    "AgentTag",
    "PermSession",
    "PermWeb",
    "PermTag",
  ]) {
    expect(joined).toContain(label);
    try {
      await app.press(`text:/${label}/`);
      pressable.push(label);
    } catch (error) {
      expect(String(error)).toContain("no pressable view");
    }
  }
  expect(pressable).toEqual([]);
  expect(app.storage()["reply-visit"]).toBeUndefined();

  // Only the valid session ref chip (with untrusted title rendered as text) opens.
  await app.press("text:/Injected/");
  expect(app.storage()["reply-visit"]).toBe(`1/${sessionA}`);
});

async function editing() {
  const app = await open("./ReplyRefProbe.tsx", { platform: "macos", width: 1200, height: 900 });
  let visits = 0;
  return {
    show: async (index: number) => {
      await app.press(`id:edit-${index}`);
      await app.wait(80);
      return app.texts().join("\n");
    },
    visit: async (label: string, target: string, nth = 0) => {
      await app.press(`text:${label} >> nth=${nth}`);
      expect(app.storage()["reply-visit"]).toBe(`${++visits}/${target}`);
    },
    inert: async (label: string) => {
      expect(app.texts().join(" ")).toContain(label);
      try {
        await app.press(`text:/${label}/`);
        throw new Error("Unexpected press");
      } catch (error) {
        expect(String(error)).toContain("no pressable view");
      }
    },
  };
}

test("a mounted reply changes destination, availability and title in place", async () => {
  const { show, visit, inert } = await editing();
  await show(0);
  await visit("Same", sessionA);
  await show(1);
  await visit("Same", sessionB);
  for (const i of [2, 3]) {
    await show(i);
    await inert("Same");
  }
  await show(0);
  await visit("Same", sessionA);
  expect(await show(4)).not.toContain("Same");
  await visit("Changed", sessionA);
  await show(5);
  await visit("Inner", sessionA);
  await inert("Inert");
});

test("each identical link, adjacent tag and hash-suffixed title has its own press", async () => {
  const { show, visit } = await editing();
  await show(6);
  await visit("Task#1", sessionA);
  for (const label of ["Task", "Same"]) {
    await visit(label, sessionA, 0);
    await visit(label, sessionA, 1);
  }
});

test("late definitions reorder destinations and hide only the unfinished suffix", async () => {
  const { show, visit } = await editing();
  await show(7);
  await visit("Same", sessionA);
  await show(8);
  await visit("Same", sessionB);
  await visit("Same", sessionA, 1);
  const partial = await show(9);
  expect(partial).toContain("See");
  expect(partial).not.toContain("Half");
  expect(partial).not.toContain("<vandra-");
  expect(await show(10)).not.toContain("<vandra-r");
});

test("a cut definition survives completion and reload, image labels and code stay literal", async () => {
  const { show, inert } = await editing();
  const network = "aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa";
  const uri = `vandra://networks/${network}/nodes/${sessionA}/sessions/${sessionA}`;
  const line = '[Note]: <vandra-ref uri="';
  expect(await show(11)).not.toContain("Half");
  const released = await show(12);
  expect(released).toContain(line);
  expect(released).toContain('title="Half');
  expect(await show(13)).toContain(`<vandra-ref uri="${uri}" title="AltWords"/>`);
  await inert("AltWords");
  const code = await show(14);
  expect(code).toContain('<vandra-ref uri="cut');
  expect(code).toContain(`<vandra-ref uri="${uri}" title="Example"/>`);
  await inert("Example");
  expect(await show(12)).toContain(line);
});

test("image titles with valid tags leave only alt text in replies and permissions", async () => {
  const app = await open("./ReplyRefProbe.tsx", { platform: "macos", width: 1200, height: 1200 });
  await app.press("id:mode-security");
  await app.waitFor("text:/Permission data text/");
  const body = app.texts().join("\n");
  for (const place of ["Reply", "Permission"]) {
    for (const kind of ["remote", "data"]) {
      const alt = `${place} ${kind} text`;
      expect(body.split(alt)).toHaveLength(2);
      expect(app.count(`role:image[${alt}]`)).toBe(0);
    }
  }
  for (const hidden of ["HiddenImageTitle", "pixel.png", "data:image/png", "x-inline-"])
    expect(body).not.toContain(hidden);
});
