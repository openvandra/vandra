import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { t } from "../shared/messages.ts";

// NotFramed stands for a page whose site does not let it show here.
export function NotFramed({ url }: { url: string }) {
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>{t("browser.notFramed")}</EmptyTitle>
      </EmptyHeader>
      <EmptyContent>
        <Button
          variant="outline"
          nativeButton={false}
          render={<a href={url} target="_blank" rel="noreferrer" />}
        >
          {t("browser.newTab")}
        </Button>
      </EmptyContent>
    </Empty>
  );
}
