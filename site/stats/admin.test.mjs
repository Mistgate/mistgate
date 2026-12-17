import test from "node:test";
import assert from "node:assert/strict";
import { generateKeyPair, exportJWK, createLocalJWKSet, SignJWT } from "jose";
import { handle } from "./admin.js";

const { publicKey, privateKey } = await generateKeyPair("RS256");
const jwk = await exportJWK(publicKey); jwk.kid = "test";
const keys = createLocalJWKSet({ keys: [jwk] });
const env = { ACCESS_TEAM: "team.example.com", ACCESS_AUD: "audience", OWNER_EMAIL: "owner@example.com", ASSETS: { fetch: async () => new Response("asset") } };
const claims = { iss: "https://team.example.com", aud: "audience", email: "owner@example.com", exp: Math.floor(Date.now() / 1000) + 300 };
const token = async (overrides = {}) => new SignJWT({ ...claims, ...overrides }).setProtectedHeader({ alg: "RS256", kid: "test" }).sign(privateKey);
const request = (path, jwt) => new Request(`https://admin.example.com${path}`, { headers: jwt ? { "Cf-Access-Jwt-Assertion": jwt } : {} });
const b64 = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");

test("all requests fail closed for invalid Access assertions", async () => {
  const hs = await new SignJWT(claims).setProtectedHeader({ alg: "HS256", kid: "test" }).sign(new TextEncoder().encode("a sufficiently long test secret"));
  const none = `${b64({ alg: "none" })}.${b64(claims)}.`;
  const tokens = [undefined, none, hs, await token({ aud: "wrong" }), await token({ iss: "https://wrong.example.com" }), await token({ exp: 1 }), await token({ email: "other@example.com" })];
  for (const jwt of tokens) {
    const response = await handle(request("/index.html", jwt), env, keys);
    assert.equal(response.status, 403); assert.equal(await response.text(), "");
    assert.equal(response.headers.get("Cache-Control"), "no-store");
    assert.equal(response.headers.get("X-Frame-Options"), "DENY");
  }
  assert.equal((await handle(request("/", await token()), { ...env, OWNER_EMAIL: "" }, keys)).status, 403);
});

test("query validates columns and binds filter values", async () => {
  const jwt = await token(); let recorded;
  const db = { prepare(sql) { return { bind(...values) { recorded = { sql, values }; return { all: async () => ({ results: [{ key: "a", n: 2 }] }) }; } }; } };
  const settings = { ...env, DB: db };
  assert.equal((await handle(request("/api/q?by=1%3Bdrop", jwt), settings, keys)).status, 400);
  assert.equal((await handle(request("/api/q?by=day&evil=x", jwt), settings, keys)).status, 400);
  assert.equal((await handle(request("/api/q?by=day&to=invalid", jwt), settings, keys)).status, 400);
  const attack = "x' OR 1=1 --";
  const response = await handle(request(`/api/q?by=day&kind=view&src=${encodeURIComponent(attack)}&from=2026-01-01&to=2026-01-31`, jwt), settings, keys);
  assert.equal(response.status, 200); assert.deepEqual(await response.json(), [{ key: "a", n: 2 }]);
  assert.ok(!recorded.sql.includes(attack)); assert.ok(recorded.sql.includes("src = ?")); assert.ok(recorded.values.includes(attack));
  assert.equal(await (await handle(request("/", jwt), settings, keys)).text(), "asset");
});
