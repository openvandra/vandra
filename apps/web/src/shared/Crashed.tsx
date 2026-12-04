import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { isImportFailure, recoverImport } from "./importRecovery.ts";
import { t } from "./messages.ts";
import { describeError, reportError } from "./shell.ts";

// CatchCrash shows what broke the page, and a way to load it again, where
// React would otherwise leave it blank.
export class CatchCrash extends Component<{ children: ReactNode }, { error?: unknown }> {
  state: { error?: unknown } = {};

  static getDerivedStateFromError(error: unknown) {
    return { error };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    if (isImportFailure(error) && recoverImport()) return;
    reportError(`${describeError(error)}${info.componentStack ?? ""}`);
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
          <CodeBlock size="sm">
            <CodeBlockContent wrap>
              {error instanceof Error ? error.message : String(error)}
            </CodeBlockContent>
          </CodeBlock>
          <Button onClick={() => location.reload()}>{t("app.reload")}</Button>
        </EmptyContent>
      </Empty>
    );
  }
}
