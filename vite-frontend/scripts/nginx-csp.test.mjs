import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { renderNginx } from "./nginx-csp.mjs";

const template = readFileSync(
  new URL("../nginx.conf", import.meta.url),
  "utf8",
);

test("API and WebSocket proxies preserve the port in the browser Host", () => {
  const proxies = template.match(/location [^{]+\{[^}]*proxy_pass[^}]*\}/g);

  assert.ok(proxies?.length);
  for (const location of proxies) {
    assert.match(location, /proxy_set_header Host \$http_host;/);
  }
});

test("same-origin default does not allow arbitrary WebSocket destinations", () => {
  for (const api of ["", "/gateway"]) {
    const output = renderNginx(template, { VITE_API_BASE: api });

    assert.equal(output, template);
    assert.doesNotMatch(output, /connect-src[^;]*\s(?:https?|wss?):\s/);
  }
});

test("API base and WebView origins affect both headers, without duplicating hosts", () => {
  const output = renderNginx(template, {
    VITE_API_BASE: "https://API.example.org:8443/panel",
    FLZX_TRUSTED_PANEL_ORIGINS:
      "https://api.example.org:8443, https://other.example.org:443/",
  });
  const expected =
    "connect-src 'self' https://challenges.cloudflare.com https://api.example.org:8443 wss://api.example.org:8443 https://other.example.org wss://other.example.org";

  assert.deepEqual(output.match(/connect-src [^;]+/g), [expected, expected]);
});

test("untrusted or malformed origins stop the build", () => {
  for (const value of [
    "http://example.org",
    "//example.org",
    "https://*.example.org",
    "https://admin@example.org",
    "https://example.org?param",
    "https://example.org;default-src *",
    "https://example.org:65536",
    "https://example.org\n",
    "https://$host",
  ]) {
    assert.throws(() => renderNginx(template, { VITE_API_BASE: value }));
  }
  for (const value of ["https://example.org/path", "https://example.org,ws:"]) {
    assert.throws(() =>
      renderNginx(template, { FLZX_TRUSTED_PANEL_ORIGINS: value }),
    );
  }
  assert.throws(() => renderNginx("", {}));
});
