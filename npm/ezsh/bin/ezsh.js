#!/usr/bin/env node
// Starts the ezsh program for this computer. npm installs it as one of the
// optional dependencies of the @nware49/ezsh package (ezsh-<platform>-<arch>),
// choosing the one whose "os" and "cpu" match.
"use strict";

const { spawn } = require("child_process");
const fs = require("fs");

const SUPPORTED = ["linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64", "win32-x64", "win32-arm64"];

function fail(message) {
  process.stderr.write("ezsh: " + message + "\n");
  process.exit(1);
}

function binaryPath() {
  const key = process.platform + "-" + process.arch;
  if (!SUPPORTED.includes(key)) {
    fail("there is no ezsh build for " + key + ". See https://github.com/nware49/ezsh#install for other ways to install.");
  }
  const pkg = "ezsh-" + key;
  const file = process.platform === "win32" ? "ezsh.exe" : "ezsh";
  let bin;
  try {
    bin = require.resolve(pkg + "/bin/" + file);
  } catch {
    fail(
      "the ezsh program for " + key + " (" + pkg + ") is not installed.\n" +
        "npm leaves it out when optional dependencies are turned off (--omit=optional, --no-optional).\n" +
        "Reinstall with:  npm install -g @nware49/ezsh"
    );
  }
  if (process.platform !== "win32") {
    try {
      fs.accessSync(bin, fs.constants.X_OK);
    } catch {
      try {
        fs.chmodSync(bin, 0o755);
      } catch {}
    }
  }
  return bin;
}

const bin = binaryPath();
const child = spawn(bin, process.argv.slice(2), { stdio: "inherit" });

// Ctrl+C, Ctrl+\ and closing the terminal signal ezsh directly (it is in the
// same process group), and ezsh decides what they mean: Ctrl+C cancels a
// request in progress. Node must not exit on them meanwhile. A SIGTERM sent
// to this process alone is passed on.
const ignored = process.platform === "win32" ? ["SIGINT", "SIGHUP", "SIGBREAK"] : ["SIGINT", "SIGQUIT", "SIGHUP"];
for (const sig of ignored) process.on(sig, () => {});
process.on("SIGTERM", () => child.kill("SIGTERM"));

child.on("error", (err) => fail("could not start " + bin + ": " + err.message));
child.on("exit", (code, signal) => {
  if (signal) {
    // End the same way ezsh did, so the shell sees the signal.
    process.removeAllListeners(signal);
    process.kill(process.pid, signal);
    return;
  }
  process.exit(code === null ? 1 : code);
});
