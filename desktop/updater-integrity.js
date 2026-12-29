const { createPublicKey, verify: verifySignature } = require("crypto");

const RELEASE_PUBLIC_KEY_PEM = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEA8jlraC9U08YRWtQTX94eUDuCakoYiQx8U82g26EFvzI=
-----END PUBLIC KEY-----
`;
const RELEASE_PUBLIC_KEY = createPublicKey(RELEASE_PUBLIC_KEY_PEM);

function verifySignedChecksumManifest(manifest, signature, fileName, publicKey = RELEASE_PUBLIC_KEY) {
  if (manifest == null || (Buffer.isBuffer(manifest) && manifest.length === 0) || manifest === "") {
    throw new Error("SHA256SUMS is missing");
  }
  const bytes = Buffer.isBuffer(manifest) ? manifest : Buffer.from(manifest, "utf8");
  if (!Buffer.isBuffer(signature) || signature.length === 0) {
    throw new Error("SHA256SUMS signature is missing");
  }
  if (!verifySignature(null, bytes, publicKey, signature)) {
    throw new Error("SHA256SUMS signature is invalid");
  }

  const text = bytes.toString("utf8");
  if (!Buffer.from(text, "utf8").equals(bytes)) {
    throw new Error("SHA256SUMS is not valid UTF-8");
  }
  const matches = text.split(/\r?\n/)
    .map((line) => line.trim().split(/\s+/))
    .filter((columns) => columns[1] === fileName);
  if (matches.length === 0) {
    throw new Error("checksum for " + fileName + " not found in SHA256SUMS");
  }
  if (matches.length !== 1 || matches[0].length !== 2 || !/^[0-9a-fA-F]{64}$/.test(matches[0][0])) {
    throw new Error("invalid or ambiguous checksum for " + fileName + " in SHA256SUMS");
  }
  return matches[0][0].toLowerCase();
}

// Nama file kanal electron-updater per platform/arch — dua puluh baris di
// Provider.getChannelFilePrefix: linux x64 = latest-linux.yml, linux arm64 =
// latest-linux-arm64.yml, mac = latest-mac.yml, windows = latest.yml.
function channelFileName(platform, arch) {
  if (platform === "darwin") return "latest-mac.yml";
  if (platform === "linux") {
    const suffix = arch === "x64" || !arch ? "" : "-" + arch;
    return "latest-linux" + suffix + ".yml";
  }
  return "latest.yml";
}

// verifySignedManifestHash: pastikan isi file (mis. latest*.yml) SHA256-nya
// sama dengan entri `fileName` di SHA256SUMS yang tanda tangannya valid.
function verifySignedManifestHash(manifest, signature, fileName, content, publicKey) {
  const expected = verifySignedChecksumManifest(manifest, signature, fileName, publicKey);
  const actual = require("crypto").createHash("sha256").update(content).digest("hex");
  if (actual !== expected) throw new Error("checksum mismatch for " + fileName);
  return true;
}

module.exports = { verifySignedChecksumManifest, channelFileName, verifySignedManifestHash };
