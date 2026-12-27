import { expect, test } from "nsh/test";
import { mentionStatus } from "./mention-status.ts";
import { mentionConversationList, mentionFileList } from "./views/mentionSuggestions.ts";

test("file status cannot hide matching root conversations or the conversation submenu", () => {
  const choices = [{ label: "Synthetic Alpha" }];
  for (const status of ["loading", "failed"] as const) {
    expect(mentionStatus("ALPHA", [], choices, status)).toBe("ready");
    expect(mentionStatus("absent", [], choices, status)).toBe(status);
    expect(mentionStatus(" Alpha ", [], choices, status)).toBe(status);
    expect(mentionStatus("Alpha", [mentionFileList], choices, status)).toBe(status);
    expect(mentionStatus("absent", [mentionConversationList], choices, status)).toBe("ready");
    expect(mentionStatus("", [], choices, status)).toBe("ready");
    expect(mentionStatus("", [mentionFileList], choices, status)).toBe(status);
    expect(mentionStatus(null, [mentionFileList], choices, status)).toBe("ready");
  }
});
