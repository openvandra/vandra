import { create } from "@bufbuild/protobuf";
import { OptionKind, RequestSchema } from "@vandra/app";
import { mount, Storage, View } from "nsh";
import { PermissionView } from "./src/views/PermissionView.tsx";

function RequestProbe(props: { guest: boolean }) {
  const role = props.guest ? "guest" : "owner";
  const request = create(RequestSchema, {
    guest: props.guest ? { name: "Synthetic guest" } : undefined,
    kind: {
      case: "permission",
      value: {
        tool: "Synthetic tool",
        options: [
          { id: `${role}-allow`, label: "Allow", kind: OptionKind.ALLOW_ONCE },
          { id: `${role}-deny`, label: "Deny", kind: OptionKind.REJECT },
        ],
      },
    },
  });
  return (
    <PermissionView
      request={request}
      connected
      pending={false}
      accepted={false}
      uncertain={false}
      error=""
      onAnswer={(option) => void Storage.setItem(role, option)}
    />
  );
}

mount(() => (
  <View class="flex-1">
    <RequestProbe guest={false} />
    <RequestProbe guest />
  </View>
));
