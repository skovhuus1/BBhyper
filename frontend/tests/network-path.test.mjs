import test from "node:test";
import assert from "node:assert/strict";
import { networkPath } from "../src/network-path.ts";

test("VLAN paths use host, generation and all NICs without double counting",()=>{
  const group={vlan:20,generation:"current"};
  const vm={kind:"vm",hostId:"a",networkVlan:20,networkGeneration:"current"};
  const extra={...vm,networkVlan:1,additionalNetworkAdapters:[group,group]};
  const port={binding:{groups:[group]},linkUp:false};
  const old={binding:{groups:[{vlan:20,generation:"old"}]}};
  const path=networkPath("a",group,[vm,extra,{...vm,hostId:"b"},{...vm,networkGeneration:"old"},{...vm,kind:"host"}],[port,old]);
  assert.deepEqual(path.guests,[vm,extra]);
  assert.deepEqual(path.links,[port]);
  assert.equal(path.mismatch,true);
});
test("Missing measurements stay distinct from no attached ports",()=>{
  assert.equal(networkPath("a",{vlan:1},[],null).links,undefined);
  assert.deepEqual(networkPath("a",{vlan:1},[],[]).links,[]);
});
