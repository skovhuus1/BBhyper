import test from "node:test";
import assert from "node:assert/strict";
import {addresses,assignment} from "../src/ipam.ts";
const pool={id:"p",vlan:20,subnet:"192.168.0.0/23",first:"192.168.0.255",last:"192.168.1.1",dns:"192.168.0.1"};
const r={host:"h",guest:"web",pool:"p",address:pool.first,generation:"g"};
test("find first gap across octets, ignore other pools and detect exhaustion",()=>{
  const last={...r,address:pool.last};
  assert.deepEqual(addresses(pool,[r,last,{...r,pool:"x"}]),{capacity:3,used:2,free:1,next:"192.168.1.0"});
  assert.equal(addresses(pool,[r,last,{...r,address:"192.168.1.0"}]).next,"");
});
test("only unused reservations with matching host, name, generation and VLAN can fill the wizard",()=>{
  const plan={pools:[pool],reservations:[r]};
  assert.deepEqual(assignment(plan,"h",20,"g"," web "),{address:pool.first+"/23",gateway:"",dns:pool.dns});
  for(const args of [["x",20,"g","web"],["h",21,"g","web"],["h",20,"old","web"],["h",20,"g","db"]]){
    assert.equal(assignment(plan,...args),undefined);
  }
  assert.equal(assignment({...plan,reservations:[{...r,vm:"claimed"}]},"h",20,"g","web"),undefined);
});
