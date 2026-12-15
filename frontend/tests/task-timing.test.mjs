import assert from "node:assert/strict";
import test from "node:test";
import { taskTiming } from "../src/task-timing.ts";

const running = { status: "running", startedAt: "2026-01-01T10:00:00Z" };
const now = Date.parse("2026-01-01T12:01:02Z");

test("duration is live only while a job is active", () => {
  assert.equal(taskTiming(running, now).duration, "02:01:02");
  assert.equal(taskTiming({ ...running, status: "failed" }, now).duration, "—");
  assert.equal(taskTiming({ ...running, finishedAt: "2026-01-01T10:00:45Z", status: "failed" }, now).duration, "00:00:45");
  assert.equal(taskTiming({ status: "queued" }, now).pending, false);
  assert.equal(taskTiming(running, 0).duration, "—");
});

test("only a confirmed job is complete, including post-download verification", () => {
  const transfer = { ...running, kind: "vm.create-with-media", progress: { bytes: 999, total: 1000 } };
  assert.equal(taskTiming(transfer).percent, 99);
  transfer.progress.bytes++;
  assert.equal(taskTiming(transfer).percent, undefined);
  assert.equal(taskTiming(transfer).pending, true);
  assert.equal(taskTiming({ ...transfer, status: "completed" }).percent, 100);
  assert.equal(taskTiming({ ...running, kind: "storage.zfs.scrub", result: { progress: 32.5 } }).percent, 32.5);
  assert.equal(taskTiming({ ...running, kind: "vm.power", request: { action: "shutdown" }, phase: "vm_shutdown_accepted" }).percent, undefined);
});
