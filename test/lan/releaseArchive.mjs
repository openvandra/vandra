import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, verify } from "node:crypto";
import { createReadStream, existsSync, readFileSync, statSync } from "node:fs";
import { resolve } from "node:path";

function read(path) {
  assert.ok(statSync(path).size < 65536);
  return readFileSync(path, "utf8");
}

function checkedSums(dir, source) {
  const prefix = `vandra-release-attest-v1\n${source}\n`;
  if (dir === "candidate" && existsSync(`${dir}/receipt`)) {
    const receipt = read(`${dir}/receipt`);
    assert.ok(receipt.startsWith(prefix));
    return receipt.slice(prefix.length);
  }
  const sums = read(`${dir}/SHA256SUMS`);
  const signature = Buffer.from(read(`${dir}/RELEASE.sig`).trim(), "base64");
  const x = Buffer.from(read("release-key").trim(), "base64").toString("base64url");
  const key = { kty: "OKP", crv: "Ed25519", x };
  assert.ok(verify(null, Buffer.from(prefix + sums), { key, format: "jwk" }, signature));
  return sums;
}

function run(program, ...args) {
  return execFileSync(program, args, { encoding: "utf8", timeout: 30000, stdio: "pipe" }).trim();
}

export async function archive(dir, root) {
  const source = read(`${dir}/SOURCE`);
  const { version, tree, commit } = JSON.parse(source);
  assert.equal(version, read(`${dir}/version`));
  assert.match(version, /^\d+\.\d+\.\d+(-test)?$/);
  assert.match(tree, /^[a-f0-9]{40}$/);
  const sums = checkedSums(dir, source);
  const zip = `${dir}/Vandra.app.zip`;
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(zip)) hash.update(chunk);
  const digest = hash.digest("hex");
  const entries = sums.split("\n").filter((line) => line.endsWith("  Vandra.app.zip"));
  if (entries.length !== 1 || entries[0] !== `${digest}  Vandra.app.zip`) {
    console.error(`${dir}: ZIP digest mismatch`);
    throw new Error();
  }
  const destination = resolve(root, dir);
  run("/usr/bin/ditto", "-x", "-k", zip, destination);
  const app = `${destination}/Vandra.app`;
  const helper = `${app}/Contents/Helpers/vandra`;
  const requirement =
    "=anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists";
  for (const path of [app, helper]) {
    run("/usr/bin/codesign", "--verify", "--strict", "--deep", "-R", requirement, path);
  }
  const plist = `${app}/Contents/Info.plist`;
  assert.equal(
    run("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", plist),
    version,
  );
  const stamp = run("go", "version", "-m", helper);
  assert.match(commit, /^[a-f0-9]{40}$/);
  assert.ok(stamp.includes(`vcs.revision=${commit}`) && stamp.includes("vcs.modified=false"));
  console.log(`${dir} ${version} tree=${tree} sha256=${digest} verified`);
  return { helper, version };
}
