#!/usr/bin/env bash
set -euo pipefail
cd apps/nsh
python3 prepare-nsh-base.py
plan="$RUNNER_TEMP/gtk-plan.txt"
node --input-type=module > "$plan" <<'JAVASCRIPT'
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { runInNewContext } from 'node:vm';

const emit = (fields) => console.log(fields.map(field => Buffer.from(field).toString('base64')).join('|'));

for (const group of ['session-switch', 'local-onboarding', 'draft-submit']) {
  const names = [];
  const source = readFileSync(`${group}.test.ts`, 'utf8');
  const declaration = 'import { expect, open, test } from "nsh/test";';
  if (!source.startsWith(declaration)) throw new Error('Review test registration imports');
  const unavailable = () => { throw new Error('Registration must not execute test bodies'); };
  runInNewContext(stripTypeScriptTypes(source.replace(declaration, '')), {
    test: (name) => names.push(name), open: unavailable, expect: unavailable,
  });
  if (!names.length || new Set(names).size !== names.length) throw new Error('Invalid test names');
  if (group !== 'draft-submit') {
    emit([group, '', JSON.stringify(names)]);
    continue;
  }
  const compose = 'cancelled marked text stays out of a pasted and submitted draft';
  if (!names.includes(compose)) throw new Error('Review GTK compose exception');
  console.error(`GTK unsupported (retained in headless/native): ${compose}`);
  for (const name of names) {
    if (name === compose) continue;
    if (names.some(other => other !== name && other.includes(name))) throw new Error('Ambiguous filter');
    emit([group, name, JSON.stringify([name])]);
  }
}
JAVASCRIPT

while IFS='|' read -r group filter expected; do
  group=$(printf '%s' "$group" | base64 --decode)
  filter=$(printf '%s' "$filter" | base64 --decode)
  expected=$(printf '%s' "$expected" | base64 --decode)
  report="$RUNNER_TEMP/gtk-${group}.xml"
  rm -f "$report"
  args=(--target linux --junit "$report")
  if [ -n "$filter" ]; then args+=(--filter "$filter"); fi
  dbus-run-session -- xvfb-run -a timeout 2400 nsh --verbose test "${args[@]}" "$group.test.ts"
  python3 - "$report" "$expected" <<'PYTHON'
import json
import sys
import xml.etree.ElementTree as ET

cases = list(ET.parse(sys.argv[1]).getroot().iter("testcase"))
expected = json.loads(sys.argv[2])
if sorted(case.get("name") for case in cases) != sorted(expected) or any(
    case.find(status) is not None
    for case in cases for status in ("failure", "error", "skipped")
):
    raise SystemExit("GTK tests missing, failed or skipped")
print(f"GTK verified: {len(cases)} passed, 0 skipped")
PYTHON
done < "$plan"
git diff --exit-code -- nsh.lock
