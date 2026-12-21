#!/usr/bin/env node
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const ED25519_SPKI_PREFIX = Buffer.from('302a300506032b6570032100', 'hex');

const SMALL_ORDER_ED25519_HEX = new Set([
  '0000000000000000000000000000000000000000000000000000000000000000',
  '0100000000000000000000000000000000000000000000000000000000000000',
  'ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f',
  '0000000000000000000000000000000000000000000000000000000000000080',
  '0100000000000000000000000000000000000000000000000000000000000080',
  'ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff',
  'c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a',
  'c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa',
  '26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05',
  '26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85',
]);

export const PLATFORM_TARGETS = Object.freeze([
  {
    target: 'darwin-aarch64',
    assetName: 'aura-desktop-macos-arm64.app.tar.gz',
    sigName: 'aura-desktop-macos-arm64.app.tar.gz.sig',
  },
  {
    target: 'linux-x86_64',
    assetName: 'aura-desktop-linux-x64.AppImage',
    sigName: 'aura-desktop-linux-x64.AppImage.sig',
  },
  {
    target: 'windows-x86_64',
    assetName: 'aura-desktop-windows-x64-setup.exe',
    sigName: 'aura-desktop-windows-x64-setup.exe.sig',
  },
]);

function decodeStrictBase64(raw, label) {
  const cleaned = String(raw || '').trim();
  if (!cleaned || cleaned.length % 4 !== 0 || !/^[A-Za-z0-9+/]+={0,2}$/.test(cleaned)) {
    throw new Error(`${label} is not valid standard base64`);
  }
  return Buffer.from(cleaned, 'base64');
}

export function parseMinisignPubkey(pubkeyB64) {
  const decodedText = decodeStrictBase64(pubkeyB64, 'minisign public key').toString('utf8');
  const lines = decodedText
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
  if (lines.length < 2 || !lines[0].startsWith('untrusted comment:')) {
    throw new Error('minisign public key must contain untrusted comment and key line');
  }
  const raw = decodeStrictBase64(lines[1], 'minisign public key body');
  if (raw.length !== 42 || raw.subarray(0, 2).toString('ascii') !== 'Ed') {
    throw new Error('minisign public key must be 42-byte Ed25519 Ed format');
  }
  const keyId = Buffer.from(raw.subarray(2, 10));
  const rawPublicKey = Buffer.from(raw.subarray(10, 42));
  if (SMALL_ORDER_ED25519_HEX.has(rawPublicKey.toString('hex'))) {
    throw new Error('minisign Ed25519 public key is a small-order point');
  }
  const keyObject = crypto.createPublicKey({
    key: Buffer.concat([ED25519_SPKI_PREFIX, rawPublicKey]),
    format: 'der',
    type: 'spki',
  });
  return {
    keyId,
    rawPublicKey,
    keyObject,
    pubkeyB64: String(pubkeyB64).trim(),
  };
}

export function loadPinnedPubkeyFromTauriConfig(tauriConfPath) {
  const raw = fs.readFileSync(tauriConfPath, 'utf8');
  const parsed = JSON.parse(raw);
  const pubkeyB64 = parsed?.plugins?.updater?.pubkey;
  if (typeof pubkeyB64 !== 'string' || !pubkeyB64.trim()) {
    throw new Error('tauri.conf.json is missing plugins.updater.pubkey');
  }
  return parseMinisignPubkey(pubkeyB64);
}

export function parseMinisignSignature(signatureB64) {
  const trimmed = String(signatureB64 || '').trim();
  const decodedText = decodeStrictBase64(trimmed, 'minisign signature').toString('utf8');
  const lines = decodedText
    .replace(/\r\n/g, '\n')
    .split('\n')
    .filter((line) => line.length > 0);
  if (lines.length !== 4) {
    throw new Error(`minisign signature must contain exactly 4 lines, got ${lines.length}`);
  }
  if (!lines[0].startsWith('untrusted comment: ')) {
    throw new Error('minisign signature line 1 must start with untrusted comment');
  }
  if (!lines[2].startsWith('trusted comment: ')) {
    throw new Error('minisign signature line 3 must start with trusted comment');
  }
  const sigBox = decodeStrictBase64(lines[1], 'minisign signature box');
  if (sigBox.length !== 74) {
    throw new Error(`minisign signature box must be 74 bytes, got ${sigBox.length}`);
  }
  const algorithm = sigBox.subarray(0, 2).toString('ascii');
  if (algorithm !== 'ED' && algorithm !== 'Ed') {
    throw new Error(`unsupported minisign signature algorithm: ${algorithm}`);
  }
  const keyId = Buffer.from(sigBox.subarray(2, 10));
  const signature = Buffer.from(sigBox.subarray(10, 74));
  const trustedComment = lines[2].slice('trusted comment: '.length);
  const globalSignature = decodeStrictBase64(lines[3], 'minisign global signature');
  if (globalSignature.length !== 64) {
    throw new Error(`minisign global signature must be 64 bytes, got ${globalSignature.length}`);
  }
  return {
    signatureB64: trimmed,
    algorithm,
    keyId,
    signature,
    trustedComment,
    globalSignature,
  };
}

export function verifyMinisignSignature({ data, signatureB64, pubkey }) {
  const parsed = parseMinisignSignature(signatureB64);
  if (!parsed.keyId.equals(pubkey.keyId)) {
    throw new Error(
      `minisign key ID mismatch: signature=${parsed.keyId.toString('hex')} pinned=${pubkey.keyId.toString('hex')}`,
    );
  }
  const payload =
    parsed.algorithm === 'ED' ? crypto.createHash('blake2b512').update(data).digest() : Buffer.from(data);
  const primaryOk = crypto.verify(null, payload, pubkey.keyObject, parsed.signature);
  if (!primaryOk) {
    throw new Error('minisign primary Ed25519 signature verification failed');
  }
  const globalPayload = Buffer.concat([parsed.signature, Buffer.from(parsed.trustedComment, 'utf8')]);
  const globalOk = crypto.verify(null, globalPayload, pubkey.keyObject, parsed.globalSignature);
  if (!globalOk) {
    throw new Error('minisign global Ed25519 signature verification failed');
  }
  return parsed;
}

export function encodeMinisignPubkey({ publicKeyObject, keyId }) {
  if (!Buffer.isBuffer(keyId) || keyId.length !== 8) {
    throw new Error('minisign keyId must be an 8-byte Buffer');
  }
  const spki = publicKeyObject.export({ format: 'der', type: 'spki' });
  if (!spki.subarray(0, ED25519_SPKI_PREFIX.length).equals(ED25519_SPKI_PREFIX) || spki.length !== 44) {
    throw new Error('expected Ed25519 SPKI public key');
  }
  const rawPub = spki.subarray(ED25519_SPKI_PREFIX.length);
  const keyBox = Buffer.concat([Buffer.from('Ed', 'ascii'), keyId, rawPub]);
  const keyIdHex = Buffer.from(keyId).reverse().toString('hex').toUpperCase();
  const text = `untrusted comment: minisign public key: ${keyIdHex}\n${keyBox.toString('base64')}\n`;
  return Buffer.from(text, 'utf8').toString('base64');
}

export function signMinisignArtifact({ data, privateKeyObject, keyId, trustedComment, prehash = true }) {
  if (!Buffer.isBuffer(keyId) || keyId.length !== 8) {
    throw new Error('minisign keyId must be an 8-byte Buffer');
  }
  const alg = prehash ? 'ED' : 'Ed';
  const payload = prehash ? crypto.createHash('blake2b512').update(data).digest() : Buffer.from(data);
  const sig = crypto.sign(null, payload, privateKeyObject);
  const sigBox = Buffer.concat([Buffer.from(alg, 'ascii'), keyId, sig]);
  const comment = trustedComment || 'timestamp:1766275200\tfile:artifact';
  const globalPayload = Buffer.concat([sig, Buffer.from(comment, 'utf8')]);
  const globalSig = crypto.sign(null, globalPayload, privateKeyObject);
  const text = [
    'untrusted comment: signature from tauri secret key',
    sigBox.toString('base64'),
    `trusted comment: ${comment}`,
    globalSig.toString('base64'),
  ].join('\n') + '\n';
  return Buffer.from(text, 'utf8').toString('base64');
}

export function validateReleaseSigningPolicy({ gitRef, signingKeyPresent }) {
  const ref = String(gitRef || '').trim();
  const isTagRelease = ref.startsWith('refs/tags/v');
  if (isTagRelease && !signingKeyPresent) {
    throw new Error('TAURI_SIGNING_PRIVATE_KEY is required when publishing versioned v* release tags');
  }
  return { isTagRelease, signingRequired: isTagRelease };
}

export function resolveReleaseVersion({ gitRef, tauriConfPath, runNumber }) {
  const ref = String(gitRef || '').trim();
  if (ref.startsWith('refs/tags/v')) {
    const version = ref.slice('refs/tags/v'.length);
    if (!/^\d+\.\d+\.\d+([-.][0-9A-Za-z.]+)?$/.test(version)) {
      throw new Error(`release tag version is not valid semver: ${version}`);
    }
    return version;
  }
  const conf = JSON.parse(fs.readFileSync(tauriConfPath, 'utf8'));
  const base = String(conf?.version || '').trim();
  const match = /^(\d+)\.(\d+)\.(\d+)$/.exec(base);
  if (!match) {
    throw new Error(`tauri.conf.json version must be MAJOR.MINOR.PATCH, got: ${base}`);
  }
  const major = Number(match[1]);
  const minor = Number(match[2]);
  const patch = Number(match[3]) + 1;
  const suffix = Number.isInteger(Number(runNumber)) && Number(runNumber) > 0 ? Number(runNumber) : 1;
  return `${major}.${minor}.${patch}-preview.${suffix}`;
}

export function buildAndVerifyLatestJson({
  version,
  notes,
  pubDate,
  repo,
  tag,
  distDir,
  tauriConfPath,
}) {
  const normalizedVersion = String(version || '').trim().replace(/^v/, '');
  if (!/^\d+\.\d+\.\d+([-.][0-9A-Za-z.]+)?$/.test(normalizedVersion)) {
    throw new Error(`invalid release semver version: ${version}`);
  }
  const normalizedRepo = String(repo || '').trim();
  if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(normalizedRepo)) {
    throw new Error(`invalid GitHub repository slug: ${repo}`);
  }
  const normalizedTag = String(tag || '').trim();
  if (!normalizedTag || /[\s/\\]/.test(normalizedTag)) {
    throw new Error(`invalid GitHub release tag: ${tag}`);
  }
  const resolvedPubDate = String(pubDate || new Date().toISOString()).trim();
  if (Number.isNaN(Date.parse(resolvedPubDate))) {
    throw new Error(`invalid ISO-8601 pub_date: ${pubDate}`);
  }
  const pubkey = loadPinnedPubkeyFromTauriConfig(tauriConfPath);
  const platforms = {};

  for (const spec of PLATFORM_TARGETS) {
    const assetPath = path.join(distDir, spec.assetName);
    const sigPath = path.join(distDir, spec.sigName);
    if (!fs.existsSync(assetPath)) {
      throw new Error(`missing updater artifact for ${spec.target}: ${spec.assetName}`);
    }
    if (!fs.existsSync(sigPath)) {
      throw new Error(`missing minisign signature for ${spec.target}: ${spec.sigName}`);
    }
    const artifactBytes = fs.readFileSync(assetPath);
    const signatureB64 = fs.readFileSync(sigPath, 'utf8').trim();
    verifyMinisignSignature({ data: artifactBytes, signatureB64, pubkey });
    const url = `https://github.com/${normalizedRepo}/releases/download/${encodeURIComponent(normalizedTag)}/${spec.assetName}`;
    platforms[spec.target] = {
      signature: signatureB64,
      url,
    };
  }

  return {
    version: normalizedVersion,
    notes: String(notes || '').trim(),
    pub_date: resolvedPubDate,
    platforms,
  };
}

function parseCliArgs(argv) {
  const flags = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (!arg.startsWith('--')) {
      throw new Error(`unexpected positional argument: ${arg}`);
    }
    const key = arg.slice(2);
    if (key === 'check-signing-policy' || key === 'resolve-release-version') {
      flags[key] = true;
      continue;
    }
    const value = argv[i + 1];
    if (value === undefined || value.startsWith('--')) {
      throw new Error(`missing value for --${key}`);
    }
    flags[key] = value;
    i += 1;
  }
  return flags;
}

function runCli(argv) {
  const flags = parseCliArgs(argv);
  const tauriConfPath = flags['tauri-conf'] || 'clients/desktop/src-tauri/tauri.conf.json';

  if (flags['check-signing-policy']) {
    const gitRef = flags['git-ref'] || process.env.GITHUB_REF || '';
    const signingKeyPresent = Boolean((process.env.TAURI_SIGNING_PRIVATE_KEY || '').trim());
    const result = validateReleaseSigningPolicy({ gitRef, signingKeyPresent });
    process.stdout.write(
      `signing policy ok (ref=${gitRef || 'local'}, is_tag=${result.isTagRelease}, key_present=${signingKeyPresent})\n`,
    );
    return;
  }

  if (flags['resolve-release-version']) {
    const gitRef = flags['git-ref'] || process.env.GITHUB_REF || '';
    const runNumber = flags['run-number'] || process.env.GITHUB_RUN_NUMBER || '1';
    const resolved = resolveReleaseVersion({ gitRef, tauriConfPath, runNumber });
    process.stdout.write(`${resolved}\n`);
    return;
  }

  const notes = flags['notes-file']
    ? fs.readFileSync(flags['notes-file'], 'utf8')
    : flags.notes || '';
  const manifest = buildAndVerifyLatestJson({
    version: flags.version,
    notes,
    pubDate: flags['pub-date'] || new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    repo: flags.repo,
    tag: flags.tag,
    distDir: flags['dist-dir'],
    tauriConfPath,
  });
  const serialized = `${JSON.stringify(manifest, null, 2)}\n`;
  if (flags.out) {
    fs.writeFileSync(flags.out, serialized, { mode: 0o644 });
  } else {
    process.stdout.write(serialized);
  }
}

const isMain = process.argv[1] && pathToFileURL(path.resolve(process.argv[1])).href === import.meta.url;
if (isMain) {
  try {
    runCli(process.argv.slice(2));
  } catch (err) {
    process.stderr.write(`error: ${err instanceof Error ? err.message : String(err)}\n`);
    process.exit(1);
  }
}
