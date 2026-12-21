import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  PLATFORM_TARGETS,
  buildAndVerifyLatestJson,
  encodeMinisignPubkey,
  loadPinnedPubkeyFromTauriConfig,
  resolveReleaseVersion,
  signMinisignArtifact,
  validateReleaseSigningPolicy,
  verifyMinisignSignature,
} from './build-desktop-latest-json.mjs';

function makeTempFixture() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aura-desktop-latest-test-'));
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const keyId = crypto.randomBytes(8);
  const pubkeyB64 = encodeMinisignPubkey({ publicKeyObject: publicKey, keyId });
  const tauriConfPath = path.join(dir, 'tauri.conf.json');
  fs.writeFileSync(
    tauriConfPath,
    JSON.stringify(
      {
        version: '0.1.0',
        plugins: {
          updater: {
            endpoints: ['https://github.com/anggasct/aura/releases/latest/download/latest.json'],
            pubkey: pubkeyB64,
          },
        },
      },
      null,
      2,
    ),
  );
  const distDir = path.join(dir, 'dist');
  fs.mkdirSync(distDir);
  for (const spec of PLATFORM_TARGETS) {
    const content = Buffer.from(`signed-payload-for-${spec.target}-${spec.assetName}`, 'utf8');
    fs.writeFileSync(path.join(distDir, spec.assetName), content);
    const sig = signMinisignArtifact({
      data: content,
      privateKeyObject: privateKey,
      keyId,
      trustedComment: `timestamp:1766275200\tfile:${spec.assetName}`,
      prehash: true,
    });
    fs.writeFileSync(path.join(distDir, spec.sigName), sig);
  }
  return { dir, distDir, tauriConfPath, publicKey, privateKey, keyId, pubkeyB64 };
}

test('loads and parses the real pinned minisign pubkey from clients/desktop/src-tauri/tauri.conf.json', () => {
  const repoConf = path.resolve(import.meta.dirname, '..', 'clients/desktop/src-tauri/tauri.conf.json');
  const parsed = loadPinnedPubkeyFromTauriConfig(repoConf);
  assert.equal(parsed.keyId.length, 8);
  assert.equal(parsed.rawPublicKey.length, 32);
  assert.equal(parsed.keyObject.asymmetricKeyType, 'ed25519');
});

test('generates and cryptographically verifies latest.json across windows-x86_64, darwin-aarch64, and linux-x86_64', () => {
  const fixture = makeTempFixture();
  try {
    const manifest = buildAndVerifyLatestJson({
      version: 'v0.2.0',
      notes: 'Signed production release',
      pubDate: '2026-12-21T00:00:00Z',
      repo: 'anggasct/aura',
      tag: 'v0.2.0',
      distDir: fixture.distDir,
      tauriConfPath: fixture.tauriConfPath,
    });

    assert.equal(manifest.version, '0.2.0');
    assert.equal(manifest.notes, 'Signed production release');
    assert.equal(manifest.pub_date, '2026-12-21T00:00:00Z');
    assert.deepEqual(Object.keys(manifest.platforms).sort(), [
      'darwin-aarch64',
      'linux-x86_64',
      'windows-x86_64',
    ]);
    assert.equal(
      manifest.platforms['windows-x86_64'].url,
      'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-windows-x64-setup.exe',
    );
    assert.equal(
      manifest.platforms['darwin-aarch64'].url,
      'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-macos-arm64.app.tar.gz',
    );
    assert.equal(
      manifest.platforms['linux-x86_64'].url,
      'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-linux-x64.AppImage',
    );

    const pubkey = loadPinnedPubkeyFromTauriConfig(fixture.tauriConfPath);
    for (const spec of PLATFORM_TARGETS) {
      const artifactBytes = fs.readFileSync(path.join(fixture.distDir, spec.assetName));
      const verified = verifyMinisignSignature({
        data: artifactBytes,
        signatureB64: manifest.platforms[spec.target].signature,
        pubkey,
      });
      assert.equal(verified.algorithm, 'ED');
    }
  } finally {
    fs.rmSync(fixture.dir, { recursive: true, force: true });
  }
});

test('rejects tampered artifact bytes or tampered signature fail-closed', () => {
  const fixture = makeTempFixture();
  try {
    const winAsset = path.join(fixture.distDir, 'aura-desktop-windows-x64-setup.exe');
    fs.appendFileSync(winAsset, Buffer.from('tampered'));

    assert.throws(
      () =>
        buildAndVerifyLatestJson({
          version: '0.2.0',
          notes: 'Tampered release',
          pubDate: '2026-12-21T00:00:00Z',
          repo: 'anggasct/aura',
          tag: 'v0.2.0',
          distDir: fixture.distDir,
          tauriConfPath: fixture.tauriConfPath,
        }),
      /signature verification failed/,
    );
  } finally {
    fs.rmSync(fixture.dir, { recursive: true, force: true });
  }
});

test('rejects signatures signed by a different minisign keypair fail-closed', () => {
  const fixture = makeTempFixture();
  try {
    const wrongKeypair = crypto.generateKeyPairSync('ed25519');
    const wrongPubB64 = encodeMinisignPubkey({
      publicKeyObject: wrongKeypair.publicKey,
      keyId: crypto.randomBytes(8),
    });
    fs.writeFileSync(
      fixture.tauriConfPath,
      JSON.stringify({ version: '0.1.0', plugins: { updater: { pubkey: wrongPubB64 } } }),
    );

    assert.throws(
      () =>
        buildAndVerifyLatestJson({
          version: '0.2.0',
          notes: 'Wrong pubkey release',
          pubDate: '2026-12-21T00:00:00Z',
          repo: 'anggasct/aura',
          tag: 'v0.2.0',
          distDir: fixture.distDir,
          tauriConfPath: fixture.tauriConfPath,
        }),
      /key ID mismatch/,
    );
  } finally {
    fs.rmSync(fixture.dir, { recursive: true, force: true });
  }
});

test('rejects tampered trusted comment global signature fail-closed', () => {
  const fixture = makeTempFixture();
  try {
    const sigPath = path.join(fixture.distDir, 'aura-desktop-linux-x64.AppImage.sig');
    const decoded = Buffer.from(fs.readFileSync(sigPath, 'utf8').trim(), 'base64').toString('utf8');
    const tamperedText = decoded.replace('\ntrusted comment: ', '\ntrusted comment: forged-');
    assert.notEqual(tamperedText, decoded);
    fs.writeFileSync(sigPath, Buffer.from(tamperedText, 'utf8').toString('base64'));

    assert.throws(
      () =>
        buildAndVerifyLatestJson({
          version: '0.2.0',
          notes: 'Tampered trusted comment',
          pubDate: '2026-12-21T00:00:00Z',
          repo: 'anggasct/aura',
          tag: 'v0.2.0',
          distDir: fixture.distDir,
          tauriConfPath: fixture.tauriConfPath,
        }),
      /global Ed25519 signature verification failed/,
    );
  } finally {
    fs.rmSync(fixture.dir, { recursive: true, force: true });
  }
});

test('CLI fails closed on v* release tag when TAURI_SIGNING_PRIVATE_KEY is missing', () => {
  const scriptPath = path.resolve(import.meta.dirname, 'build-desktop-latest-json.mjs');
  const env = { ...process.env };
  delete env.TAURI_SIGNING_PRIVATE_KEY;
  const res = spawnSync(
    process.execPath,
    [scriptPath, '--check-signing-policy', '--git-ref', 'refs/tags/v0.2.0'],
    { env, encoding: 'utf8' },
  );
  assert.equal(res.status, 1);
  assert.match(res.stderr, /TAURI_SIGNING_PRIVATE_KEY is required/);
});

test('fails closed when TAURI_SIGNING_PRIVATE_KEY is missing on v* release tags', () => {
  assert.throws(
    () =>
      validateReleaseSigningPolicy({
        gitRef: 'refs/tags/v0.2.0',
        signingKeyPresent: false,
      }),
    /TAURI_SIGNING_PRIVATE_KEY is required/,
  );

  const tagOk = validateReleaseSigningPolicy({
    gitRef: 'refs/tags/v0.2.0',
    signingKeyPresent: true,
  });
  assert.equal(tagOk.isTagRelease, true);
  assert.equal(tagOk.signingRequired, true);

  const mainPreview = validateReleaseSigningPolicy({
    gitRef: 'refs/heads/main',
    signingKeyPresent: false,
  });
  assert.equal(mainPreview.isTagRelease, false);
  assert.equal(mainPreview.signingRequired, false);
});

test('resolves semver release versions for v* tags and rolling main previews', () => {
  const fixture = makeTempFixture();
  try {
    assert.equal(
      resolveReleaseVersion({
        gitRef: 'refs/tags/v0.2.0',
        tauriConfPath: fixture.tauriConfPath,
        runNumber: '99',
      }),
      '0.2.0',
    );
    assert.equal(
      resolveReleaseVersion({
        gitRef: 'refs/heads/main',
        tauriConfPath: fixture.tauriConfPath,
        runNumber: '42',
      }),
      '0.1.1-preview.42',
    );
  } finally {
    fs.rmSync(fixture.dir, { recursive: true, force: true });
  }
});
