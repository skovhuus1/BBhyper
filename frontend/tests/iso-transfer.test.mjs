import assert from "node:assert/strict";
import test from "node:test";
import { transferISO } from "../src/iso-transfer.ts";

const chunk = 4 * 2 ** 20;
const size = chunk + 2048;
const receipt = { name: "test.iso", bytes: size, policy: "PERMANENT" };
function fixture() {
  const calls = [];
  const controller = new AbortController();
  const state = { size, offset: 0 };
  const io = {
    size, signal: controller.signal,
    begin: async () => { calls.push("begin"); return { ...state }; },
    append: async (start, end) => {
      calls.push([start, end]);
      assert.equal(state.offset, start);
      state.offset = end;
      return { ...state };
    },
    finish: async () => { calls.push("finish"); state.result = receipt; return { ...state }; },
    progress: () => {},
    invalid: () => Error("invalid receipt"),
    retryable: error => error instanceof TypeError,
  };
  return { calls, controller, io, state };
}

test("a lost chunk response resumes at the committed host offset", async () => {
  const { calls, io } = fixture();
  const append = io.append;
  io.append = async (...args) => {
    const state = await append(...args);
    if (state.offset === chunk) throw new TypeError("disconnected");
    return state;
  };
  assert.deepEqual(await transferISO(io, async () => {}), receipt);
  assert.deepEqual(calls, ["begin", [0, chunk], "begin", [chunk, size], "finish"]);
});

test("a lost publication response retrieves the original permanent receipt", async () => {
  const { calls, io } = fixture();
  const finish = io.finish;
  io.finish = async () => { await finish(); throw new TypeError("disconnect"); };
  assert.deepEqual(await transferISO(io, async () => {}), receipt);
  assert.deepEqual(calls, ["begin", [0, chunk], [chunk, size], "finish", "begin"]);
});

test("pause interrupts automatic recovery and persistent errors have a finite retry budget", async () => {
  const { controller, io } = fixture();
  const delays = [];
  io.begin = async () => { throw new TypeError("offline"); };
  await assert.rejects(transferISO(io, async (_, ms) => delays.push(ms)), /offline/);
  assert.deepEqual(delays, [1000, 2000, 4000]);
  const pending = transferISO(io);
  await new Promise(resolve => setImmediate(resolve));
  controller.abort();
  await assert.rejects(pending, { name: "AbortError" });
});

test("invalid responses and checksum errors stop immediately", async () => {
  for (const bad of [{ offset: -1 }, { offset: 12 }, { size: size + 1 }, { result: receipt }]) {
    const { state, io, calls } = fixture();
    Object.assign(state, bad);
    await assert.rejects(transferISO(io), /invalid receipt/);
    assert.deepEqual(calls, ["begin"]);
  }
  const { io } = fixture();
  io.finish = async () => { throw Error("checksum"); };
  await assert.rejects(transferISO(io, assert.fail), /checksum/);
});

test("a restarted host cannot rewind a confirmed chunk in the same transfer", async () => {
  const { io, state } = fixture();
  state.offset = chunk;
  io.append = async () => { state.offset = 0; throw new TypeError("reset"); };
  await assert.rejects(transferISO(io, async () => {}), /invalid receipt/);
});
