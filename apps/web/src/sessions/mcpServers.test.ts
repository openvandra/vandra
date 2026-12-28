import { create } from "@bufbuild/protobuf";
import { McpServerSchema, McpTransport } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  buildSaveInit,
  emptyForm,
  formFromServer,
  magpieHubPresetForm,
  mergeMcpServers,
  parseMcpServersJson,
  toggleDisabledToolInit,
  toggleEnabledInit,
  validServerName,
} from "./mcpServers.ts";

describe("mcpServers", () => {
  it("rejects reserved and malformed server names", () => {
    expect(validServerName("github")).toBe(true);
    expect(validServerName("my_mcp-1")).toBe(true);
    expect(validServerName("vandra")).toBe(false);
    expect(validServerName("Vandra")).toBe(false);
    expect(validServerName("vandra_custom")).toBe(false);
    expect(validServerName("-bad")).toBe(false);
    expect(validServerName("has space")).toBe(false);
  });

  it("merges servers across nodes keeping the newest revision per id", () => {
    const older = create(McpServerSchema, {
      id: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      name: "zeta",
      transport: McpTransport.HTTP,
      url: "https://old.example/mcp",
      updatedMs: 10n,
    });
    const newer = create(McpServerSchema, {
      id: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      name: "zeta",
      transport: McpTransport.HTTP,
      url: "https://new.example/mcp",
      updatedMs: 20n,
    });
    const other = create(McpServerSchema, {
      id: "bbbbbbbbbbbbbbbbbbbbbbbbbb",
      name: "alpha",
      transport: McpTransport.STDIO,
      command: "npx",
      updatedMs: 15n,
    });
    const merged = mergeMcpServers([[older], [newer, other]]);
    expect(merged.map((s) => s.name)).toEqual(["alpha", "zeta"]);
    expect(merged[1]?.url).toBe("https://new.example/mcp");
  });

  it("preserves kept secrets on edit and replaces updated ones", () => {
    const existing = create(McpServerSchema, {
      id: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      name: "linear",
      transport: McpTransport.HTTP,
      url: "https://mcp.linear.app/mcp",
      headers: [
        { name: "Authorization", hint: "…1234" },
        { name: "X-Workspace", hint: "" },
      ],
      enabled: true,
      agents: ["claude", "codex"],
      disabledTools: ["delete_issue"],
      startupTimeoutSec: 30,
      callTimeoutSec: 90,
      local: true,
      direct: true,
    });
    const form = formFromServer(existing);
    form.headerRows = [
      form.headerRows[0]!,
      { id: "kept-X-Workspace", key: "X-Workspace", value: "acme", kept: true, hint: "" },
      { id: "row-new", key: "X-New", value: "fresh", kept: false, hint: "" },
    ];
    const built = buildSaveInit(form);
    expect(built.ok).toBe(true);
    if (!built.ok) return;
    expect(built.init.keepHeaders).toEqual(["Authorization"]);
    expect(built.init.headers).toEqual({ "X-Workspace": "acme", "X-New": "fresh" });
    expect(built.init.disabledTools).toEqual(["delete_issue"]);
    expect(built.init.startupTimeoutSec).toBe(30);
    expect(built.init.callTimeoutSec).toBe(90);
    expect(built.init.local).toBe(true);
    expect(built.init.direct).toBe(true);
  });

  it("validates stdio, remote, and timeout bounds", () => {
    const stdio = {
      ...emptyForm(),
      name: "fs",
      transport: "stdio" as const,
      command: "npx",
      argsText: "-y\n@modelcontextprotocol/server-filesystem\n/tmp",
    };
    const built = buildSaveInit(stdio);
    expect(built.ok).toBe(true);
    if (built.ok) {
      expect(built.init.args).toEqual(["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]);
    }

    expect(
      buildSaveInit({ ...emptyForm(), name: "bad-url", transport: "http", url: "ftp://x" }),
    ).toEqual({ ok: false, reason: "url" });

    expect(
      buildSaveInit({
        ...emptyForm(),
        name: "bad-timeout",
        transport: "http",
        url: "https://example.com",
        callTimeoutSec: "9999",
      }),
    ).toEqual({ ok: false, reason: "timeout" });
  });

  it("toggles enabled and disabledTools while keeping existing secrets", () => {
    const srv = create(McpServerSchema, {
      id: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      name: "docs",
      transport: McpTransport.STDIO,
      command: "mcp-docs",
      args: ["--port", "0"],
      env: [{ name: "API_TOKEN", hint: "…9999" }],
      enabled: true,
      disabledTools: ["write_doc"],
    });
    const toggled = toggleEnabledInit(srv, false);
    expect(toggled.enabled).toBe(false);
    expect(toggled.keepEnv).toEqual(["API_TOKEN"]);
    expect(toggled.disabledTools).toEqual(["write_doc"]);

    const addedDisable = toggleDisabledToolInit(srv, "delete_doc", false);
    expect(addedDisable.disabledTools).toEqual(["delete_doc", "write_doc"]);
    expect(addedDisable.keepEnv).toEqual(["API_TOKEN"]);

    const reEnabled = toggleDisabledToolInit(srv, "write_doc", true);
    expect(reEnabled.disabledTools).toEqual([]);
  });

  it("parses standard mcpServers JSON snippets and builds Magpie Hub preset", () => {
    const parsed = parseMcpServersJson(
      JSON.stringify({
        mcpServers: {
          github: {
            command: "npx",
            args: ["-y", "@modelcontextprotocol/server-github"],
            env: { GITHUB_TOKEN: "ghp_synthetic" },
          },
          hub: {
            type: "http",
            url: "http://127.0.0.1:3425/mcp/magpie/hub",
            headers: { Authorization: "Bearer key" },
          },
          legacy: {
            transport: "sse",
            url: "https://example.com/sse",
          },
        },
      }),
    );
    expect(parsed.ok).toBe(true);
    if (parsed.ok) {
      expect(parsed.servers).toHaveLength(3);
      expect(parsed.servers[0]?.transport).toBe(McpTransport.STDIO);
      expect(parsed.servers[1]?.transport).toBe(McpTransport.HTTP);
      expect(parsed.servers[2]?.transport).toBe(McpTransport.SSE);
    }

    const preset = magpieHubPresetForm();
    expect(preset.name).toBe("magpie");
    expect(preset.transport).toBe("http");
    expect(preset.direct).toBe(true);
    expect(preset.headerRows[0]?.key).toBe("Authorization");
  });
});
