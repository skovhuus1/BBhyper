import test from "node:test";
import assert from "node:assert/strict";
import { networkPath, compareNetworks } from "../src/network-path.ts";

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

test("preflight checks both hosts and secondary adapters for VLAN, link, tagging and MTU",()=>{
  const group={vlan:20,generation:"current"};
  const host={id:"a",status:"reachable",capabilities:{portGroups:[group]}};
  const target={...host,id:"b"};
  const vm={hostId:"a",networkVlan:20,networkGeneration:"current",networkMtu:1500};
  const port={device:{mtu:1500},linkUp:true,binding:{groups:[group]}};
  const inventory=[{hostId:"a",ports:[port]},{hostId:"b",ports:[port]}];
  const check=(v=vm,h=target,data=inventory)=>compareNetworks(v,host,h,data)[0].issues;
  assert.deepEqual(check(),[]);
  assert.deepEqual(check(vm,{...target,capabilities:{portGroups:[]}}),["vlan"]);
  assert.ok(check({...vm,networkGeneration:"previous"}).includes("generation"));
  assert.ok(check({...vm,stale:true}).includes("stale"));
  assert.ok(check(vm,{...target,status:"offline"}).includes("unavailable"));
  assert.ok(check(vm,target,[]).includes("unknown"));
  const broken={...port,linkUp:false,device:{mtu:1400},binding:{groups:[group],untagged:true}};
  assert.deepEqual(check(vm,target,[inventory[0],{hostId:"b",ports:[broken]}]),["down","mtu","tag"]);
  const extra={...vm,additionalNetworkAdapters:[{slot:2,vlan:30}]};
  assert.deepEqual(compareNetworks(extra,host,target,inventory)[1].issues,["vlan"]);
});
