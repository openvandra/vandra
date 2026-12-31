import { type ProviderSignInFollow, providerAccountLink } from "@vandra/app";

export type SignInState =
  | { phase: "idle" | "starting" | "submitting" }
  | { phase: "challenge"; link: URL }
  | { phase: "failed"; link?: URL };

export function validSignInCode(value: string): boolean {
  return (
    !!value.trim() && !/[\r\n]/.test(value.trim()) && new TextEncoder().encode(value).length <= 4096
  );
}

export function providerSignIn(
  open: () => Promise<ProviderSignInFollow>,
  update: (state: SignInState) => void,
) {
  let generation = 0;
  let channel: ProviderSignInFollow | undefined;
  let awaitingCode = false;
  function finish(state: SignInState) {
    generation++;
    awaitingCode = false;
    channel?.end();
    channel = undefined;
    update(state);
  }
  async function start() {
    finish({ phase: "starting" });
    const attempt = generation;
    try {
      const follow = await open();
      if (attempt !== generation) return follow.end();
      channel = follow;
      for (;;) {
        const next = await follow.next();
        if (attempt !== generation) return;
        const event = next?.event;
        if (event?.case === "done") {
          return finish(
            event.value.signedIn
              ? { phase: "idle" }
              : {
                  phase: "failed",
                  link: providerAccountLink(event.value.verificationUrl, "verification"),
                },
          );
        }
        if (event?.case !== "challenge") return finish({ phase: "failed" });
        const link = providerAccountLink(event.value.url, "challenge");
        if (!link) return finish({ phase: "failed" });
        awaitingCode = true;
        update({ phase: "challenge", link });
      }
    } catch {
      if (attempt === generation) finish({ phase: "failed" });
    }
  }
  async function submit(code: string) {
    if (!channel || !awaitingCode || !validSignInCode(code)) return;
    const attempt = generation;
    awaitingCode = false;
    update({ phase: "submitting" });
    try {
      await channel.reply(code.trim());
    } catch {
      if (attempt === generation) finish({ phase: "failed" });
    }
  }
  return { start, submit, cancel: () => finish({ phase: "idle" }) };
}
