import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { useMessages } from "../shared/useMessages.ts";

// NotFramed stands for a page whose site does not let it show here; with
// onShow, for one on whichever machine opens it, to show here once asked.
export function NotFramed({ url, onShow }: { url: string; onShow?: () => void }) {
  const t = useMessages();
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>
          {onShow ? t("browser.thisDevice", { host: hostOf(url) }) : t("browser.notFramed")}
        </EmptyTitle>
      </EmptyHeader>
      <EmptyContent className="flex-row flex-wrap justify-center">
        {onShow && (
          <Button variant="outline" onClick={onShow}>
            {t("browser.showHere")}
          </Button>
        )}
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

const hostOf = (url: string) => {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
};
