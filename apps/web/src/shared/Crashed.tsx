import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { DiagnosticsButton } from "./DiagnosticsButton.tsx";
import { useMasking } from "./Masked.tsx";
import { privateText } from "./masking.ts";
import { t } from "./messages.ts";
import { reportError } from "./shell.ts";

// CatchCrash shows what broke the page, and a way to load it again, where
// React would otherwise leave it blank.
export class CatchCrash extends Component<{ children: ReactNode }, { error?: unknown }> {
  state: { error?: unknown } = {};

  static getDerivedStateFromError(error: unknown) {
    // A thrown object may have no string conversion. Keep the recovery controls usable.
    return { error: error instanceof Error || typeof error === "string" ? error : "Error" };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    reportError(error, "render", info.componentStack ?? "");
  }

  render() {
    if (!("error" in this.state)) return this.props.children;
    const { error } = this.state;
    return (
      <Empty className="min-h-dvh" role="alert">
        <EmptyHeader>
          <EmptyTitle>{t("app.crashed")}</EmptyTitle>
        </EmptyHeader>
        <EmptyContent>
          <DiagnosticsButton />
          <CodeBlock size="sm">
            <CodeBlockContent wrap>
              <CrashMessage error={error} />
            </CodeBlockContent>
          </CodeBlock>
          <Button onClick={() => location.reload()}>{t("app.reload")}</Button>
        </EmptyContent>
      </Empty>
    );
  }
}

function CrashMessage({ error }: { error: unknown }) {
  return privateText(error instanceof Error ? error.message : String(error), useMasking());
}
