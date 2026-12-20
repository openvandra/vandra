import { lazy, Suspense, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { useMessages } from "../shared/useMessages.ts";

const ManualReader = lazy(() => import("./ManualReader.tsx"));
const manuals = ["user", "integration"] as const;
export type Manual = (typeof manuals)[number];

export function Manuals() {
  const t = useMessages();
  const [manual, setManual] = useState<Manual>("user");
  return (
    <Dialog>
      <div className="flex flex-wrap items-center justify-center gap-x-4">
        {manuals.map((name) => (
          <DialogTrigger
            key={name}
            render={<Button variant="link" className="px-0 text-muted-foreground" />}
            onClick={() => setManual(name)}
          >
            {t(`manual.${name}`)}
          </DialogTrigger>
        ))}
      </div>
      <DialogContent size="full" className="sm:max-w-3xl" closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>{t(`manual.${manual}`)}</DialogTitle>
        </DialogHeader>
        <DialogBody key={manual}>
          <Suspense fallback={t("app.loading")}>
            <ManualReader manual={manual} onOpen={setManual} />
          </Suspense>
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}
