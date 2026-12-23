import { readdirSync, readFileSync } from "node:fs";
import { parse } from "@babel/parser";

const rawComponent = new Set(["FieldError", "AgentRequestError"]);
const protectedText = new Set(["PrivateError", "PrivateRequestError", "PrivateErrorText"]);
const detail =
  /^(?:err|errors?|message|problem|rejected|lastError|report)$|(?:Errors?|[Ee]rrorMessage|[Ff]ailureMessage)$/;
const display =
  /^(?:title|label|aria-label|aria-description|description|children|text|value|placeholder|status|notice|alt|content|message)$/;

function children(node) {
  return Object.values(node)
    .flat()
    .filter((v) => v && typeof v.type === "string");
}

// Follow displayed values, ignoring control flow such as error && <Retry />.
// Nested JSX has its own checks, including attributes on private components.
function exposes(node) {
  switch (node.type) {
    case "Identifier":
      return detail.test(node.name);
    case "MemberExpression":
    case "OptionalMemberExpression":
      return (
        exposes(node.object) ||
        exposes(node.property) ||
        (node.computed && detail.test(node.property.value))
      );
    case "CallExpression":
      return (
        node.callee.name !== "privateText" &&
        node.callee.name !== "Boolean" &&
        (exposes(node.callee) || node.arguments.some(exposes))
      );
    case "ConditionalExpression":
      return exposes(node.consequent) || exposes(node.alternate);
    case "LogicalExpression":
      return (node.operator !== "&&" && exposes(node.left)) || exposes(node.right);
    case "ObjectProperty":
      return exposes(node.value);
    case "BinaryExpression":
      return node.operator === "+" && (exposes(node.left) || exposes(node.right));
    case "UnaryExpression":
    case "ArrowFunctionExpression":
    case "JSXElement":
    case "JSXFragment":
      return false;
    default:
      return children(node).some(exposes);
  }
}

export function unsafeLines(source, file = "") {
  const lines = new Set();
  function visit(node, parent) {
    const report = () => lines.add(node.loc.start.line);
    if (node.type === "ImportSpecifier" && rawComponent.has(node.imported.name)) report();
    if (
      node.type === "ImportDeclaration" &&
      /\/folder-picker(\.tsx)?$/.test(node.source.value) &&
      file !== "sessions/ProjectFolders.tsx"
    )
      report();
    if (
      node.type === "JSXOpeningElement" &&
      rawComponent.has(node.name.name ?? node.name.property?.name)
    )
      report();
    if (node.type === "JSXExpressionContainer") {
      const visible =
        parent.type === "JSXAttribute"
          ? display.test(parent.name.name)
          : !protectedText.has(parent.openingElement?.name.name);
      if (visible && exposes(node.expression)) report();
    }
    if (
      node.type === "CallExpression" &&
      node.callee.object?.name === "toast" &&
      node.callee.property?.name === "add" &&
      node.arguments.some(exposes)
    )
      report();
    for (const child of children(node)) visit(child, node);
  }
  visit(parse(source, { sourceType: "module", plugins: ["typescript", "jsx"] }).program);
  return [...lines];
}

if (import.meta.main) {
  const root = new URL("../src/", import.meta.url);
  for (const file of readdirSync(root, { recursive: true })) {
    // Registry components are consumed through the app's wrappers.
    if (
      !file.endsWith(".tsx") ||
      file.endsWith(".test.tsx") ||
      file === "shared/PrivateError.tsx" ||
      (file.startsWith("components/") &&
        !file.startsWith("components/agent-app/") &&
        file !== "components/agent-turn.tsx")
    )
      continue;
    for (const line of unsafeLines(readFileSync(new URL(file, root), "utf8"), file)) {
      console.error(
        `${file}:${line} Use PrivateError, PrivateRequestError or privateText for error details.`,
      );
      process.exitCode = 1;
    }
  }
}
