// Vandra's extension for pi, loaded by every pi a Vandra Node runs. It
// holds tool calls to the session's level, asking Vandra where the level
// says to, and offers the tools of the Node's turn, which Vandra runs.
// Both reach Vandra as dialogs over pi's RPC mode, marked with the turn's
// token; VANDRA_PI says the token, the level and the tools. Where the
// session runs through a provider given Vandra, it registers that too.
import fs from "node:fs";
import path from "node:path";

const READS = new Set(["read", "grep", "find", "ls"]);
const EDITS = new Set(["edit", "write"]);
const PREFIX = "vandra_";
// MODELS_WAIT bounds asking an endpoint which models it offers.
const MODELS_WAIT = 15000;
const MAX_MODELS = 512;

export default async function (pi) {
  let turn;
  try {
    turn = JSON.parse(process.env.VANDRA_PI || "");
  } catch {
    return;
  }
  if (turn.managedCompact) {
    pi.on("session_before_compact", async (event) => {
      if (event.reason !== "manual") return { cancel: true };
    });
  }
  // The gate below is registered whatever becomes of the provider.
  const provider = turn.provider && (await registerProvider(pi, turn.provider));
  const ask = (kind, body) => JSON.stringify({ vandra: turn.token, kind, ...body });

  pi.on("session_start", async (_event, ctx) => {
    ctx.ui.setStatus("vandra", `${turn.token} ${turn.level}`);
    // Through a provider pi runs one of its models: where none was named,
    // its first.
    if (provider && ctx.model?.provider !== provider.id && provider.first) {
      const model = ctx.modelRegistry.find(provider.id, provider.first);
      if (model) await pi.setModel(model);
    }
  });

  pi.on("tool_call", async (event, ctx) => {
    const name = event.toolName;
    if (turn.level === "full" || READS.has(name) || name.startsWith(PREFIX)) return;
    if (turn.level === "read-only") {
      return {
        block: true,
        reason: "This conversation is read-only: it may read and search, nothing more.",
      };
    }
    if (turn.level === "auto-edit" && EDITS.has(name) && inside(ctx.cwd, event.input?.path)) return;
    const answer = await ctx.ui.select(
      ask("permission", { tool: name, input: event.input, call: event.toolCallId }),
      ["allow", "deny"],
    );
    if (answer !== "allow") return { block: true, reason: "The user declined this." };
  });

  for (const tool of turn.tools || []) {
    pi.registerTool({
      name: PREFIX + tool.name,
      label: tool.name,
      description: tool.description,
      parameters: tool.parameters,
      async execute(callId, params, _signal, _onUpdate, ctx) {
        const reply = await ctx.ui.editor(
          ask("call", { tool: tool.name, call: callId, args: params }),
          "",
        );
        let answer;
        try {
          answer = JSON.parse(reply);
        } catch {
          throw new Error(`Vandra did not run ${tool.name}.`);
        }
        if (!answer.ok) throw new Error(answer.text);
        return { content: [{ type: "text", text: answer.text }], details: {} };
      },
    });
  }
}

// inside says whether file, as a tool names it, is within dir, following
// links as far as the file's folders exist.
function inside(dir, file) {
  if (typeof file !== "string" || !dir) return false;
  const root = real(dir);
  let target = path.resolve(dir, file);
  const rest = [];
  while (!fs.existsSync(target)) {
    const up = path.dirname(target);
    if (up === target) return false;
    rest.unshift(path.basename(target));
    target = up;
  }
  const full = path.join(real(target), ...rest);
  return full === root || full.startsWith(root + path.sep);
}

function real(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return path.resolve(p);
  }
}

// registerProvider has pi reach provider p: its listed models, else
// those its endpoint offers, of which it returns the first. A key that cannot be read leaves it without
// one, for the endpoint to refuse.
async function registerProvider(pi, p) {
  let key = "";
  try {
    key = fs.readFileSync(p.keyFile, "utf8").trim();
  } catch {}
  const base = p.baseUrl.replace(/\/+$/, "");
  let models = (p.models || []).map((id) => ({ id }));
  if (models.length === 0) models = await offered(p.api, base, key);
  const listed = models.slice(0, MAX_MODELS);
  pi.registerProvider(p.id, {
    name: p.name,
    baseUrl: base,
    api: p.api,
    apiKey: key,
    models: listed.map((m) => ({
      id: m.id,
      name: m.display_name || m.id,
      reasoning: true,
      input: ["text", "image"],
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
      contextWindow:
        m.context_window || p.contextWindow || Number(p.modelWindows?.[m.id]) || 200000,
      maxTokens: m.max_output_tokens || 32000,
    })),
  });
  return { id: p.id, first: listed[0]?.id };
}

// offered lists the models an endpoint says it has, none where it says
// nothing.
async function offered(api, base, key) {
  const anthropic = api === "anthropic-messages";
  try {
    const response = await fetch(base + (anthropic ? "/v1/models" : "/models"), {
      headers: anthropic
        ? { "x-api-key": key, "anthropic-version": "2023-06-01" }
        : { authorization: `Bearer ${key}` },
      signal: AbortSignal.timeout(MODELS_WAIT),
    });
    const body = await response.json();
    return (body.data || []).filter((m) => typeof m?.id === "string" && m.id !== "");
  } catch {
    return [];
  }
}
