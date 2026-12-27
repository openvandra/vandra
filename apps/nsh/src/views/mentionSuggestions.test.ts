import type { ComposerSuggestion } from "agentui/native";
import { expect, test } from "nsh/test";
import { mentionSuggestions } from "./mentionSuggestions.ts";

test("grouped mentions retain Node-supplied targets and update children", () => {
  const conversation: ComposerSuggestion = {
    trigger: "@",
    id: "other-session",
    label: "Example conversation",
  };
  const file: ComposerSuggestion = {
    trigger: "@",
    id: "/example/app.ts",
    label: "app.ts",
  };
  const command: ComposerSuggestion = {
    trigger: "/",
    id: "compact",
    label: "compact",
  };
  const start = () => {};
  const first = mentionSuggestions({
    start,
    commands: [command],
    conversations: [conversation],
    files: [],
  });
  const next = mentionSuggestions({
    start,
    commands: [command],
    conversations: [conversation],
    files: [file],
  });
  expect(first.map((entry) => entry.id)).toEqual([
    "vandra-new",
    "vandra-list:conversations",
    "vandra-list:files",
    "compact",
  ]);
  expect(first[0].execute).toBe(start);
  expect(mentionSuggestions({ start, query: "New", commands: [] })[0].execute).toBe(start);
  expect(first[1].opens?.[0]).toBe(conversation);
  expect(first[2].opens).toEqual([]);
  expect(next[2].opens?.[0]).toBe(file);
  expect(next[3]).toBe(command);
  const searched = mentionSuggestions({
    start,
    query: "app",
    commands: [command],
    conversations: [conversation],
    files: [file],
  });
  expect(searched.map((entry) => entry.id)).toEqual([
    "vandra-list:conversations",
    "vandra-list:files",
    "compact",
  ]);
  expect(searched[0].opens?.[0].group).toBe("Conversations");
  expect(searched[1].opens?.[0].group).toBe("Files");
  const nested = mentionSuggestions({
    start,
    query: "app",
    path: ["vandra-list:files"],
    commands: [],
    conversations: [conversation],
    files: [file],
  });
  expect(nested[1].opens?.[0].group).toBe(undefined);
});

test("a single offered category remains directly selectable", () => {
  const file: ComposerSuggestion = {
    trigger: "@",
    id: "/example/app.ts",
    label: "app.ts",
  };
  expect(mentionSuggestions({ commands: [], files: [file] })).toEqual([file]);
});
