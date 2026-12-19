import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Button } from "@/components/ui/button";
import { Field, FieldError } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { pageDiagnostics } from "./diagnostics.ts";
import { t } from "./messages.ts";
import { shellApp } from "./shell.ts";

export function DiagnosticsButton() {
  const [report, setReport] = useState("");
  const [failed, setFailed] = useState(false);
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(report);
      setCopied(true);
      setReport("");
    } catch {
      setFailed(true);
    }
  };
  return (
    <>
      <Button
        variant="outline"
        onClick={() => {
          setFailed(false);
          setCopied(false);
          setReport(pageDiagnostics.report(navigator.userAgent, shellApp()?.installed));
        }}
      >
        {copied ? t("diagnostics.copied") : t("diagnostics.title")}
      </Button>
      <FieldDialog
        open={!!report}
        onOpenChange={(open) => {
          if (!open) setReport("");
        }}
        title={t("diagnostics.title")}
        description={t("diagnostics.hint")}
        onSave={() => void copy()}
        labels={{ save: t("diagnostics.copy"), cancel: t("dialog.cancel") }}
      >
        <Field>
          <Textarea
            readOnly
            aria-label={t("diagnostics.title")}
            value={report}
            className="max-h-64 overflow-auto font-mono text-xs"
          />
          {failed && <FieldError>{t("diagnostics.failed")}</FieldError>}
        </Field>
      </FieldDialog>
    </>
  );
}
