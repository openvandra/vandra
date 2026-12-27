import { create } from "@bufbuild/protobuf";
import { EngineSchema, ExitParticipationSchema } from "@vandra/app";
import { mount, Storage, View } from "nsh";
import { ExitSettings } from "./src/views/ExitSettings.tsx";
import { LendingSettings } from "./src/views/LendingSettings.tsx";

mount(() => (
  <View class="flex-1">
    <ExitSettings
      exits={[]}
      statuses={[]}
      onAdd={async (code, addresses) => {
        await Storage.setItem("exit", JSON.stringify({ code, addresses }));
      }}
    />
    <LendingSettings
      participation={create(ExitParticipationSchema, { off: false })}
      grants={[]}
      engines={[create(EngineSchema, { agent: "sample", name: "Sample agent", own: true })]}
      now={Date.now()}
      onCreateOffer={async (entries, _expires, label) => {
        await Storage.setItem("lending", JSON.stringify({ entries, label }));
        return "vandra-exit:example";
      }}
    />
  </View>
));
