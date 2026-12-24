// Network bounds of the CI probe-tools installer. Run: make test-demo
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, it } from "node:test";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const PROBE_TOOLS = path.join(ROOT, ".github/ci-probe-tools.sh");
const INSTALL_EXIFTOOL = path.join(ROOT, "scripts/install-exiftool.sh");
const VERSION = readFileSync(path.join(ROOT, "scripts/exiftool-version.env"), "utf8").match(
  /^EXIFTOOL_VERSION=(.+)$/m,
)[1];
// GNU timeout is on every CI runner, but not on a stock macOS.
const skip = spawnSync("timeout", ["--version"]).status !== 0;

let bin;

/** Puts a fake command on PATH that logs its arguments, then runs `body`. */
function fake(name, body = "") {
  writeFileSync(path.join(bin, name), `#!/bin/sh\necho "$*" >> "${bin}/${name}.log"\n${body}\n`, {
    mode: 0o755,
  });
}

function calls(name, prefix = "") {
  return readFileSync(path.join(bin, `${name}.log`), "utf8")
    .split("\n")
    .filter((line) => line && line.startsWith(prefix));
}

function run(script) {
  return spawnSync("bash", [script], {
    encoding: "utf8",
    timeout: 60_000,
    env: {
      PATH: `${bin}:${process.env.PATH}`,
      GITHUB_ACTIONS: "true",
      CI_NET_TIMEOUT_SECONDS: "1",
      CI_NET_RETRY_DELAY_SECONDS: "0",
    },
  });
}

beforeEach(() => {
  bin = mkdtempSync(path.join(tmpdir(), "branchdam-probetools-test-"));
  fake("sudo");
  fake("exiftool", `echo ${VERSION}`);
  fake("ffmpeg", "echo ffmpeg version 0.0");
  fake("ffprobe");
});
afterEach(() => rmSync(bin, { recursive: true, force: true }));

describe("ci-probe-tools.sh", { skip }, () => {
  it("cuts off a stalled image pull after three attempts and names the step", () => {
    fake("docker", 'if [ "$1" = pull ]; then exec sleep 30; fi');
    const res = run(PROBE_TOOLS);
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stdout, /::error::docker pull of the pinned ffmpeg image failed after 3 attempts/);
    assert.equal(calls("docker", "pull").length, 3);
    assert.equal(calls("docker", "create").length, 0);
  });

  it("carries on when a retry of the pull succeeds", () => {
    fake("apt-get");
    fake("docker", `if [ "$1" = pull ] && [ "$(grep -c ^pull "${bin}/docker.log")" -lt 3 ]; then exit 1; fi`);
    const res = run(PROBE_TOOLS);
    assert.equal(res.status, 0, res.stdout + res.stderr);
    assert.equal(calls("docker", "pull").length, 3);
    assert.equal(calls("docker", "create").length, 1);
    // No apt fast path to protect: apt-get is never run, directly or via sudo.
    assert.ok(!existsSync(path.join(bin, "apt-get.log")));
    assert.ok(!calls("sudo").some((line) => line.includes("apt")));
  });
});

describe("install-exiftool.sh", () => {
  it("bounds the download and names the step when it gives up", () => {
    fake("curl", "exit 28");
    const res = run(INSTALL_EXIFTOOL);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /::error::install-exiftool: download/);
    const [args] = calls("curl");
    assert.match(args, /--connect-timeout 20 --max-time 120 --retry 2 /);
  });
});
