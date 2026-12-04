import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { type OIDCTarget, oidcTarget } from "../node/oidc.ts";
import { BrandMark } from "../shared/BrandMark.tsx";
import { useMessages } from "../shared/useMessages.ts";

export function NodeEnrollment() {
  const t = useMessages();
  const query = new URLSearchParams(location.search);
  const name = query.get("name") ?? "";
  const challenge = query.get("challenge") ?? "";
  const valid =
    !!name && new TextEncoder().encode(name).length <= 64 && /^[A-Za-z0-9_-]{43}$/.test(challenge);
  const [target, setTarget] = useState<OIDCTarget | null>();
  useEffect(() => {
    if (!valid) return;
    const abort = new AbortController();
    void oidcTarget(location.origin, abort.signal).then((result) => {
      if (!abort.signal.aborted) setTarget(result ?? null);
    });
    return () => abort.abort();
  }, [valid]);
  return (
    <main className="flex min-h-dvh items-center justify-center bg-background p-6">
      <section className="flex w-full max-w-sm flex-col items-start gap-4">
        <BrandMark state={valid && target === undefined ? "wait" : "still"} />
        {valid && target !== null ? (
          <>
            <h1 className="wrap-anywhere font-semibold text-xl">
              {t("first.enrollTitle", { name })}
            </h1>
            <p className="text-muted-foreground text-sm">{t("first.enrollOwner")}</p>
            <form
              className="flex w-full flex-col gap-2"
              method="post"
              action="/auth/oidc/node/start"
            >
              <input name="name" type="hidden" value={name} />
              <input name="challenge" type="hidden" value={challenge} />
              {target?.providers.map((provider) => (
                <Button type="submit" name="provider" value={provider.id} key={provider.id}>
                  {t("pair.withOIDC", { name: provider.name })}
                </Button>
              ))}
            </form>
          </>
        ) : (
          <p role="alert">{t("first.enrollUnavailable")}</p>
        )}
      </section>
    </main>
  );
}
