const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const test = require("node:test");
const { verifySignedChecksumManifest, channelFileName, verifySignedManifestHash } = require("./updater-integrity");

const { privateKey, publicKey } = crypto.generateKeyPairSync("ed25519");
const fileName = "cfcode-linux-amd64.deb";
const hash = "a".repeat(64);

function sign(manifest) {
  return crypto.sign(null, Buffer.from(manifest, "utf8"), privateKey);
}

test("accepts a signed manifest and returns the target checksum", () => {
  const manifest = `${hash}  ${fileName}\n`;
  assert.equal(verifySignedChecksumManifest(manifest, sign(manifest), fileName, publicKey), hash);
});

test("rejects a missing manifest", () => {
  assert.throws(
    () => verifySignedChecksumManifest("", sign(""), fileName, publicKey),
    /SHA256SUMS.*missing/i,
  );
});

test("rejects a missing signature", () => {
  assert.throws(
    () => verifySignedChecksumManifest(`${hash}  ${fileName}\n`, null, fileName, publicKey),
    /signature.*missing/i,
  );
});

test("rejects a manifest changed after signing", () => {
  const signedManifest = `${hash}  ${fileName}\n`;
  const changedManifest = `${"b".repeat(64)}  ${fileName}\n`;
  assert.throws(
    () => verifySignedChecksumManifest(changedManifest, sign(signedManifest), fileName, publicKey),
    /signature.*invalid/i,
  );
});

test("rejects signatures from a key other than the bundled release key", () => {
  const { privateKey } = crypto.generateKeyPairSync("ed25519");
  const manifest = `${hash}  ${fileName}\n`;
  const signature = crypto.sign(null, Buffer.from(manifest, "utf8"), privateKey);
  assert.throws(
    () => verifySignedChecksumManifest(manifest, signature, fileName),
    /signature.*invalid/i,
  );
});

test("rejects a signed manifest with no checksum for the target", () => {
  const manifest = `${hash}  another-asset.deb\n`;
  assert.throws(
    () => verifySignedChecksumManifest(manifest, sign(manifest), fileName, publicKey),
    /checksum.*not found/i,
  );
});

test("channelFileName matches electron-updater per-arch channel files", () => {
  assert.equal(channelFileName("win32", "x64"), "latest.yml");
  assert.equal(channelFileName("linux", "x64"), "latest-linux.yml");
  assert.equal(channelFileName("linux", "arm64"), "latest-linux-arm64.yml");
  assert.equal(channelFileName("darwin", "arm64"), "latest-mac.yml");
});

test("verifySignedManifestHash accepts a manifest covered by the signed SHA256SUMS", () => {
  const yml = "version: 1.2.3\nfiles:\n  - url: cfcode-linux-amd64.deb\n";
  const sum = crypto.createHash("sha256").update(Buffer.from(yml, "utf8")).digest("hex");
  const manifest = `${sum}  latest-linux.yml\n`;
  assert.equal(verifySignedManifestHash(manifest, sign(manifest), "latest-linux.yml", Buffer.from(yml, "utf8"), publicKey), true);
});

test("verifySignedManifestHash rejects a swapped manifest (hash mismatch)", () => {
  const yml = "version: 1.2.3\nfiles:\n  - url: cfcode-linux-amd64.deb\n";
  const sum = crypto.createHash("sha256").update(Buffer.from(yml, "utf8")).digest("hex");
  const manifest = `${sum}  latest-linux.yml\n`;
  const tampered = Buffer.from(yml.replace("1.2.3", "9.9.9"), "utf8");
  assert.throws(
    () => verifySignedManifestHash(manifest, sign(manifest), "latest-linux.yml", tampered, publicKey),
    /checksum mismatch/i,
  );
});
