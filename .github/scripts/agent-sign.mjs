import { createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";

const secret = createPrivateKey(process.env.FLZX_AGENT_SIGNING_KEY);
if (secret.asymmetricKeyType !== "ed25519") throw new Error("Expected Ed25519 release key");
const publicKey = createPublicKey(secret);
const publicHex = Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url").toString("hex");
switch (process.argv[2]) {
  case "public":
    console.log(publicHex);
    break;
  case "sign": {
    if (process.argv.length > 3 && publicHex !== process.argv[3]) {
      throw new Error("Signing key does not match the Agent's pinned public key");
    }
    const data = readFileSync("artifacts/install.sh");
    const signature = sign(null, data, secret);
    if (!verify(null, data, publicKey, signature)) throw new Error("Release signature did not verify");
    writeFileSync("artifacts/install.sh.sig", signature);
    break;
  }
  default:
    throw new Error("Expected public or sign");
}
