import { createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";

const secret = createPrivateKey(process.env.FLZX_AGENT_SIGNING_KEY);
if (secret.asymmetricKeyType !== "ed25519") throw new Error("Expected Ed25519 release key");
const publicKey = createPublicKey(secret);
switch (process.argv[2]) {
  case "public":
    console.log(Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url").toString("hex"));
    break;
  case "sign": {
    const data = readFileSync("artifacts/install.sh");
    const signature = sign(null, data, secret);
    if (!verify(null, data, publicKey, signature)) throw new Error("Release signature did not verify");
    writeFileSync("artifacts/install.sh.sig", signature);
    break;
  }
  default:
    throw new Error("Expected public or sign");
}
