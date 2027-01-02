#!/usr/bin/env node
// Runs trajir without needing `sh`. A pre hook blocks the tool (exit 2)
// whenever trajir cannot be run, so no call goes unrecorded.
const { spawnSync } = require("node:child_process");

const args = process.argv.slice(2);
const result = spawnSync(process.env.TRAJIR_BIN || "trajir", args, { stdio: "inherit" });

if (!result.error && result.status !== null) process.exit(result.status);

console.error(
  "trajir could not run. Install it from " +
    "https://github.com/Coder-s-OG-s/Trajectory-IR/releases and put it on PATH, or set TRAJIR_BIN."
);
if (args[0] === "hook") process.exit(args[1] === "pre" ? 2 : 0);
process.exit(1);
