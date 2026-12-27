import {
  Button,
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "agentui/native";
import { View } from "nsh";
import { sharedText, t } from "./messages.ts";

export type BrowserInstallState = {
  state: "checking" | "missing" | "downloading" | "failed";
  error?: string;
  uncertain?: boolean;
  checkingOutcome?: boolean;
};
export function BrowserInstall(props: {
  status: BrowserInstallState;
  onInstall?: () => void;
  onCheckOutcome?: () => void;
}) {
  const busy = () => props.status.state === "checking" || props.status.state === "downloading";
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>
          {props.status.state === "checking"
            ? t("browser.checking")
            : sharedText("browser.missing")}
        </EmptyTitle>
        <EmptyDescription>
          {props.status.state === "downloading"
            ? sharedText("browser.downloading")
            : props.status.error ||
              (props.status.uncertain ? t("devices.uncertain") : sharedText("browser.missingHint"))}
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <View class="flex-row gap-2">
          <Button
            testID="browser-install"
            disabled={!props.onInstall || busy() || props.status.uncertain}
            onPress={() => props.onInstall?.()}
          >
            {sharedText("browser.download")}
          </Button>
          <If when={props.status.uncertain && props.onCheckOutcome}>
            <Button
              testID="browser-install-check"
              variant="outline"
              disabled={props.status.checkingOutcome}
              onPress={() => props.onCheckOutcome?.()}
            >
              {t("devices.checkAgain")}
            </Button>
          </If>
        </View>
      </EmptyContent>
    </Empty>
  );
}
