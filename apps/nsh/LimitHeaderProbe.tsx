import { create } from "@bufbuild/protobuf";
import { LimitStatus, ProviderLimitsSchema } from "@vandra/app";
import { mount, View } from "nsh";
import { languagePreference } from "./src/language.ts";
import { LimitUnknown, PlanLimitsHeader } from "./src/views/PlanLimits.tsx";

mount(() => {
  languagePreference.set("zh-Hans");
  const expired = create(ProviderLimitsSchema, {
    windows: [{ id: "old", usedFraction: 0.8, observedAtMs: 1n, resetsAtMs: 2n }],
  });
  const full = create(ProviderLimitsSchema, {
    windows: [{ id: "full", label: "Weekly plan", status: LimitStatus.REACHED }],
  });
  return (
    <View>
      <View testID="spent">
        <PlanLimitsHeader row={expired} />
      </View>
      <View testID="full">
        <PlanLimitsHeader row={full} />
      </View>
      <LimitUnknown />
    </View>
  );
});
