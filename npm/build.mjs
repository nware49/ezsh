#!/usr/bin/env node
// Builds the npm packages for a release from the binaries in dist/:
//
//   node npm/build.mjs --tag v1.0.0 [--dist dist] [--out npm-dist] [--allow-missing]
//
// It writes one package per platform (ezsh-linux-x64, ...), each holding
// that platform's ezsh binary and limited to it with "os" and "cpu", and the
// main package, @nware49/ezsh, which lists them all as optionalDependencies so npm
// installs only the matching one, plus bin/ezsh.js to start it.
//
// The binaries are found by their release names, dist/ezsh-<tag>-<os>-<arch>[.exe].
// --allow-missing skips platforms without one (CI builds only its own).
// It prints the package directories in the order to publish them: the
// platform packages first, so @nware49/ezsh never points at missing ones.

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
// The package people install. npm won't accept a plain "ezsh" (too
// similar to esm and ejs), so it lives in the maintainer's scope; the
// command it installs is still `ezsh`.
const MAIN = "@nware49/ezsh";
// The platform packages are named ezsh-<os>-<cpu>, unscoped: the npm
// organization "ezsh" (and so the @ezsh scope) belongs to someone else.
const PREFIX = "ezsh-";
const REPO = "nware49/ezsh";
const LICENSE = path.join(here, "..", "LICENSE");

// npm's process.platform / process.arch, and Go's GOOS / GOARCH.
const TARGETS = [
  { os: "linux", cpu: "x64", goos: "linux", goarch: "amd64" },
  { os: "linux", cpu: "arm64", goos: "linux", goarch: "arm64" },
  { os: "darwin", cpu: "x64", goos: "darwin", goarch: "amd64" },
  { os: "darwin", cpu: "arm64", goos: "darwin", goarch: "arm64" },
  { os: "win32", cpu: "x64", goos: "windows", goarch: "amd64" },
  { os: "win32", cpu: "arm64", goos: "windows", goarch: "arm64" },
];

function parseArgs(argv) {
  const opts = { dist: "dist", out: "npm-dist", allowMissing: false };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--allow-missing") opts.allowMissing = true;
    else if (["--tag", "--dist", "--out"].includes(a) && i + 1 < argv.length) opts[a.slice(2)] = argv[++i];
    else throw new Error("unknown argument: " + a);
  }
  if (!/^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(opts.tag || "")) {
    throw new Error("--tag must be a release tag like v1.0.0 (got " + JSON.stringify(opts.tag) + ")");
  }
  return opts;
}

const common = (version) => ({
  version,
  license: "MIT",
  homepage: "https://github.com/" + REPO + "#readme",
  repository: { type: "git", url: "git+https://github.com/" + REPO + ".git" },
  bugs: { url: "https://github.com/" + REPO + "/issues" },
});

function writeJSON(file, value) {
  fs.writeFileSync(file, JSON.stringify(value, null, 2) + "\n");
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  const version = opts.tag.slice(1);
  fs.rmSync(opts.out, { recursive: true, force: true });
  fs.mkdirSync(opts.out, { recursive: true });

  const order = [];
  const optional = {};
  for (const t of TARGETS) {
    const ext = t.goos === "windows" ? ".exe" : "";
    const src = path.join(opts.dist, `ezsh-${opts.tag}-${t.goos}-${t.goarch}${ext}`);
    const name = `${PREFIX}${t.os}-${t.cpu}`;
    if (!fs.existsSync(src)) {
      if (opts.allowMissing) continue;
      throw new Error("missing " + src);
    }
    const dir = path.join(opts.out, `${t.os}-${t.cpu}`);
    fs.mkdirSync(path.join(dir, "bin"), { recursive: true });
    const bin = path.join(dir, "bin", "ezsh" + ext);
    fs.copyFileSync(src, bin);
    fs.chmodSync(bin, 0o755);
    fs.copyFileSync(LICENSE, path.join(dir, "LICENSE"));
    writeJSON(path.join(dir, "package.json"), {
      name,
      description: `The ezsh program for ${t.os} ${t.cpu}. Install the ezsh package instead: npm install -g @nware49/ezsh`,
      ...common(version),
      os: [t.os],
      cpu: [t.cpu],
      files: ["bin"],
      preferUnplugged: true,
    });
    fs.writeFileSync(
      path.join(dir, "README.md"),
      `# ${name}\n\nThe [ezsh](https://github.com/${REPO}) program for ${t.os} ${t.cpu}.\n\n` +
        "Don't install this package directly. Install `@nware49/ezsh`, which picks the right one for your computer:\n\n" +
        "```\nnpm install -g @nware49/ezsh\n```\n"
    );
    optional[name] = version;
    order.push(dir);
  }
  if (order.length === 0) throw new Error("no binaries found in " + opts.dist);

  const main = path.join(opts.out, "ezsh");
  fs.mkdirSync(path.join(main, "bin"), { recursive: true });
  fs.copyFileSync(path.join(here, "ezsh", "bin", "ezsh.js"), path.join(main, "bin", "ezsh.js"));
  fs.chmodSync(path.join(main, "bin", "ezsh.js"), 0o755);
  fs.copyFileSync(path.join(here, "ezsh", "README.md"), path.join(main, "README.md"));
  fs.copyFileSync(LICENSE, path.join(main, "LICENSE"));
  writeJSON(path.join(main, "package.json"), {
    name: MAIN,
    description: "Describe what you want; get the right command for the shell you're actually in.",
    ...common(version),
    keywords: ["shell", "cli", "terminal", "powershell", "bash", "zsh", "fish", "llm", "ollama", "natural-language"],
    bin: { ezsh: "bin/ezsh.js" },
    files: ["bin"],
    engines: { node: ">=16" },
    optionalDependencies: optional,
  });
  order.push(main);
  for (const d of order) console.log(d);
}

try {
  main();
} catch (err) {
  console.error("npm/build.mjs: " + err.message);
  process.exit(1);
}
