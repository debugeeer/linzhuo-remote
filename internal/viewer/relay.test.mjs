import test from "node:test";
import assert from "node:assert/strict";
import { hosts, temporaryProxyCommand } from "./web/relay.js";
import { proxyDescription } from "./web/mobile-relay.js";

test("only private IPv4 addresses and valid proxy ports enter terminal commands", () => {
  for (const host of ["192.168.0.2;echo bad", "127.0.0.1", "8.8.8.8", "10.0.0.256", "192.168.01.1"]) {
    assert.equal(temporaryProxyCommand(host, "7890"), "");
  }
  for (const port of ["48731", "48735", "0", "65536", "7890 && bad"]) {
    assert.equal(temporaryProxyCommand("10.0.0.5", port), "");
  }
  assert.match(temporaryProxyCommand("10.0.0.5", "7890"), /http_proxy=http:\/\/10\.0\.0\.5:7890/);
});

test("nearby discovery never substitutes a control port for an explicit proxy", () => {
  const entries = [...hosts([
    {id:"a",address:"192.168.0.2:48731",proxyPort:7890},
    {id:"b",address:"192.168.0.3:8080"},
    {id:"c",address:"192.168.0.4:48731",proxyPort:48733},
    {id:"d",address:"10.0.0.2:8080",proxyPort:8080},
    {id:"e",address:"127.0.0.1:1234",proxyPort:7890},
  ]).values()];
  assert.deepEqual(entries.map(peer => peer.announced), [7890, 0, 0, 0]);
});

test("phone compares the system reading to the supplied value, without claiming traffic coverage", () => {
  const status = {state:"manual",host:"10.0.0.5",port:7890};
  assert.match(proxyDescription(status, "10.0.0.5", "7890"), /一致/);
  assert.match(proxyDescription(status, "10.0.0.5", "7891"), /不同/);
  assert.match(proxyDescription({state:"unavailable"}, "", ""), /无法确认/);
  assert.match(proxyDescription({state:"pac"}, "", ""), /自动代理/);
});
