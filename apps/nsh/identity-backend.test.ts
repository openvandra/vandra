import { expect, open, test } from "nsh/test";

// The native module stands in for the system: what the test counts is
// which backend the shell asks.
function system(configured: string) {
  const asked = { file: 0, keychain: 0 };
  return {
    asked,
    modules: {
      "vandra-keychain": {
        "IdentityFile.backend": () => configured,
        "IdentityFile.read": () => {
          asked.file++;
          return "file record";
        },
        "IdentityKeychain.read": () => {
          asked.keychain++;
          return "keychain record";
        },
      },
    },
  };
}

test("on macOS the shell keeps its identity in a file by default", async () => {
  const { asked, modules } = system("");
  const app = await open("./IdentityBackendProbe.tsx", { platform: "macos", modules });
  await app.waitUntil(() => !!app.storage().identity);
  expect(app.storage().identity).toBe("file record");
  expect(asked.keychain).toBe(0);
});

test("Android keeps its identity in a file whatever is configured", async () => {
  const { asked, modules } = system("keychain");
  const app = await open("./IdentityBackendProbe.tsx", { platform: "android", modules });
  await app.waitUntil(() => !!app.storage().identity);
  expect(app.storage().identity).toBe("file record");
  expect(asked.keychain).toBe(0);
});

test("the keychain is used only when asked for", async () => {
  const { asked, modules } = system("keychain");
  const app = await open("./IdentityBackendProbe.tsx", { platform: "macos", modules });
  await app.waitUntil(() => !!app.storage().identity);
  expect(app.storage().identity).toBe("keychain record");
  expect(asked.file).toBe(0);
});

test("a failed backend selection can be retried on the same store", async () => {
  let choices = 0;
  const app = await open("./ResumeIdentityProbe.tsx", {
    platform: "macos",
    modules: {
      "vandra-keychain": {
        "IdentityFile.backend": () => (++choices === 1 ? "unavailable" : "file"),
        "IdentityFile.read": () => null,
      },
    },
  });
  await app.waitUntil(() => !!app.storage().retry);
  expect(app.storage().retry).toBe("absent");
  expect(choices).toBe(2);
});
