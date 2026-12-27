import { expect, open, test } from "nsh/test";

// biome-ignore lint/suspicious/noTemplateCurlyInString: NSH's own placeholder.
const root = "${dataDir}/shared-files";
const MINUTE = 60 * 1000;
const kept = (age: number, id: number) =>
  `${root}/${Date.now() - age}-${id.toString(16).padStart(32, "0")}`;

// NSH's headless host has no dataDir, hence the fake file system. `answer` is
// what the share sheet does with each share in turn.
async function probe(
  platform: "android" | "ios",
  files: Map<string, string>,
  answer: (share: number) => "shared" | "dismissed" | "failed" = () => "shared",
) {
  const directories = new Set(
    [...files.keys()].map((path) => path.slice(0, path.lastIndexOf("/"))),
  );
  const shown: string[] = [];
  const app = await open("./DownloadProbe.tsx", {
    platform,
    modules: {
      "fs/promises": {
        mkdir: (path: string, options?: { recursive?: boolean }) => {
          if (directories.has(path) && !options?.recursive) throw new Error(`EEXIST ${path}`);
          directories.add(path);
        },
        readdir: (path: string) => {
          const names = [...directories, ...files.keys()]
            .filter((entry) => entry.startsWith(`${path}/`))
            .map((entry) => entry.slice(path.length + 1).split("/")[0]);
          return [...new Set(names)].sort();
        },
        rmdir: (path: string) => {
          if ([...files.keys()].some((file) => file.startsWith(`${path}/`)))
            throw new Error(`ENOTEMPTY ${path}`);
          directories.delete(path);
        },
        writeFile: (path: string, bytes: Uint8Array) => {
          files.set(path, new TextDecoder().decode(Uint8Array.from(Object.values(bytes))));
        },
        unlink: (path: string) => {
          if (!files.delete(path)) throw new Error(`ENOENT ${path}`);
        },
      },
      "nsh-extra": {
        "Share.available": () => true,
        "Share.show": (content: { files: string[] }) => {
          shown.push(content.files[0]);
          const action = answer(shown.length);
          if (action === "failed") throw new Error("synthetic share failure");
          return { action, target: null };
        },
      },
    },
  });
  const share = async () => {
    const count = shown.length + 1;
    await app.press("Share synthetic file");
    await app.waitUntil(
      () => shown.length === count && !app.texts().some((text) => text === "Waiting"),
    );
  };
  return { app, shown, share, directories };
}

test("Android gives each share of one name its own path and leaves the earlier file alone", async () => {
  const files = new Map<string, string>();
  const { shown, share } = await probe("android", files);
  await share();
  // What the first app was given, marked to tell it from the second share's.
  files.set(shown[0], "the first share");
  await share();
  expect(shown[0]).not.toBe(shown[1]);
  for (const path of shown) expect(path.endsWith("/synthetic.txt")).toBe(true);
  expect(files.get(shown[0])).toBe("the first share");
  expect(files.get(shown[1])).toBe("Synthetic attachment bytes.");
});

test("Android keeps at most five shares, none older than an hour", async () => {
  const recent = [1, 2, 3, 4, 5].map((n) => `${kept(n * MINUTE, n)}/synthetic.txt`);
  const files = new Map([...recent, `${kept(61 * MINUTE, 6)}/old.txt`].map((path) => [path, ""]));
  const { shown, share, directories } = await probe("android", files);
  await share();
  expect([...files.keys()].sort()).toEqual([...recent.slice(0, 4), shown[0]].sort());
  expect([...directories].filter((path) => path !== root).length).toBe(5);
});

test("Android clears expired shares when the app starts", async () => {
  const recent = `${kept(59 * MINUTE, 1)}/recent.txt`;
  const files = new Map([
    [recent, ""],
    [`${kept(61 * MINUTE, 2)}/old.txt`, ""],
  ]);
  const { app, shown } = await probe("android", files);
  await app.waitUntil(() => files.size === 1);
  expect([...files.keys()]).toEqual([recent]);
  expect(shown).toEqual([]);
});

test("Android keeps a dismissed share, which an app may have got, and removes a failed one", async () => {
  const files = new Map<string, string>();
  const { shown, share, directories } = await probe(
    "android",
    files,
    (count) => (["shared", "dismissed", "failed"] as const)[count - 1],
  );
  for (let count = 0; count < 3; count++) await share();
  expect(shown.length).toBe(3);
  expect([...files.keys()]).toEqual(shown.slice(0, 2));
  expect([...directories].filter((path) => path !== root).length).toBe(2);
});

test("iOS stages one file and removes it once the sheet closes", async () => {
  const files = new Map([[`${root}/old.txt`, "An earlier share."]]);
  const { shown, share } = await probe("ios", files);
  await share();
  await share();
  expect(shown).toEqual([`${root}/synthetic.txt`, `${root}/synthetic.txt`]);
  expect(files.size).toBe(0);
});
