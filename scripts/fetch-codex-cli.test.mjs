import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, copyFileSync, writeFileSync, readFileSync, rmSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { pathToFileURL } from 'node:url';
import test from 'node:test';

const source = resolve(import.meta.dirname);
const platforms = [
  { goos: 'linux', goarch: 'amd64', target: 'x86_64-unknown-linux-musl', executable: 'codex' },
  { goos: 'linux', goarch: 'arm64', target: 'aarch64-unknown-linux-musl', executable: 'codex' },
  { goos: 'darwin', goarch: 'amd64', target: 'x86_64-apple-darwin', executable: 'codex' },
  { goos: 'darwin', goarch: 'arm64', target: 'aarch64-apple-darwin', executable: 'codex' },
  { goos: 'windows', goarch: 'amd64', target: 'x86_64-pc-windows-msvc', executable: 'codex.exe' },
  { goos: 'windows', goarch: 'arm64', target: 'aarch64-pc-windows-msvc', executable: 'codex.exe' },
];

for (const platform of platforms) {
  for (const corrupt of [false, true]) {
    test(`${platform.goos}/${platform.goarch}: pinned download ${corrupt ? 'rejects corruption and preserves binary' : 'installs verified artifact'}`, () => {
      const cache = resolve(source, '../.cache/csgclaw-dev');
      mkdirSync(cache, { recursive: true });
      const root = mkdtempSync(join(cache, 'codex-fetch-test-'));
      try {
        const scripts = join(root, 'scripts');
        const mirror = join(root, 'mirror');
        const mirrorRelease = join(mirror, 'v1.2.3');
        const github = join(root, 'github');
        const release = join(github, 'rust-v1.2.3');
        const output = join(root, 'bundle', 'bin');
        for (const dir of [scripts, mirrorRelease, release, output]) mkdirSync(dir, { recursive: true });
        for (const file of ['fetch-codex-cli.sh', 'codex-cli-platforms.txt']) {
          copyFileSync(join(source, file), join(scripts, file));
        }
        writeFileSync(join(scripts, 'codex-cli-version.txt'), '1.2.3\n');
        const executable = platform.executable;
        const artifact = `codex-package-${platform.target}.tar.gz`;
        const mirrorArtifact = `codex-package_1.2.3_${platform.goos}_${platform.goarch}.tar.gz`;
        const artifactPath = join(release, artifact);
        const mirrorArtifactPath = join(mirrorRelease, mirrorArtifact);
        const content = Buffer.from('verified executable\n');
        const packageRoot = join(root, 'package');
        mkdirSync(join(packageRoot, 'bin'), { recursive: true });
        mkdirSync(join(packageRoot, 'codex-resources'));
        mkdirSync(join(packageRoot, 'codex-path'));
        writeFileSync(join(packageRoot, 'bin', executable), content);
        writeFileSync(join(packageRoot, 'bin', 'codex-exec-server'), 'helper');
        writeFileSync(join(packageRoot, 'codex-package.json'), '{"version":"1.2.3"}');
        writeFileSync(join(packageRoot, 'codex-resources', 'bwrap'), 'resource');
        writeFileSync(join(packageRoot, 'codex-path', 'rg'), 'search');
        execFileSync('tar', ['-czf', artifactPath, '-C', packageRoot, '.']);
        execFileSync('cp', [artifactPath, mirrorArtifactPath]);
        const digest = createHash('sha256').update(readFileSync(artifactPath)).digest('hex');
        writeFileSync(join(scripts, 'codex-cli-checksums.txt'), `${digest}  ${artifact}\n`);
        if (corrupt) writeFileSync(mirrorArtifactPath, 'corrupted download');
        writeFileSync(join(output, executable), 'previous executable');
        const result = spawnSync('bash', [join(scripts, 'fetch-codex-cli.sh'), platform.goos, platform.goarch, output], {
          env: {
            ...process.env,
            CODEX_CLI_DOWNLOAD_BASE_URL: pathToFileURL(mirror).href,
            CODEX_CLI_OFFICIAL_DOWNLOAD_BASE_URL: pathToFileURL(github).href,
          },
          encoding: 'utf8',
        });
        assert.ok(result.stdout.includes(`/v1.2.3/${mirrorArtifact}`), result.stdout);
        if (corrupt) {
          assert.notEqual(result.status, 0);
          assert.match(result.stderr, /checksum mismatch/);
          assert.equal(readFileSync(join(output, executable), 'utf8'), 'previous executable');
        } else {
          assert.equal(result.status, 0, result.stderr);
          assert.deepEqual(readFileSync(join(output, executable)), content);
          assert.equal(readFileSync(join(output, 'codex-exec-server'), 'utf8'), 'helper');
          assert.equal(readFileSync(join(output, '../codex-resources/bwrap'), 'utf8'), 'resource');
          assert.equal(readFileSync(join(output, '../codex-path/rg'), 'utf8'), 'search');
          assert.equal(JSON.parse(readFileSync(join(output, '../codex-package.json'))).version, '1.2.3');
        }
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    });
  }
}

test('falls back to the official release when the mirror download fails', () => {
  const cache = resolve(source, '../.cache/csgclaw-dev');
  mkdirSync(cache, { recursive: true });
  const root = mkdtempSync(join(cache, 'codex-fetch-fallback-test-'));
  try {
    const scripts = join(root, 'scripts');
    const mirror = join(root, 'mirror');
    const github = join(root, 'github');
    const release = join(github, 'rust-v1.2.3');
    const output = join(root, 'bundle', 'bin');
    const packageRoot = join(root, 'package');
    for (const dir of [scripts, join(mirror, 'v1.2.3'), release, output, join(packageRoot, 'bin'), join(packageRoot, 'codex-resources'), join(packageRoot, 'codex-path')]) {
      mkdirSync(dir, { recursive: true });
    }
    for (const file of ['fetch-codex-cli.sh', 'codex-cli-platforms.txt']) {
      copyFileSync(join(source, file), join(scripts, file));
    }
    writeFileSync(join(scripts, 'codex-cli-version.txt'), '1.2.3\n');
    const artifact = 'codex-package-aarch64-apple-darwin.tar.gz';
    const binary = Buffer.from('verified official executable\n');
    writeFileSync(join(packageRoot, 'bin', 'codex'), binary);
    writeFileSync(join(packageRoot, 'bin', 'codex-exec-server'), 'helper');
    writeFileSync(join(packageRoot, 'codex-package.json'), '{"version":"1.2.3"}');
    writeFileSync(join(packageRoot, 'codex-resources', 'bwrap'), 'resource');
    writeFileSync(join(packageRoot, 'codex-path', 'rg'), 'search');
    const officialArtifact = join(release, artifact);
    execFileSync('tar', ['-czf', officialArtifact, '-C', packageRoot, '.']);
    const digest = createHash('sha256').update(readFileSync(officialArtifact)).digest('hex');
    writeFileSync(join(scripts, 'codex-cli-checksums.txt'), `${digest}  ${artifact}\n`);

    const result = spawnSync('bash', [join(scripts, 'fetch-codex-cli.sh'), 'darwin', 'arm64', output], {
      env: {
        ...process.env,
        CODEX_CLI_DOWNLOAD_BASE_URL: pathToFileURL(mirror).href,
        CODEX_CLI_OFFICIAL_DOWNLOAD_BASE_URL: pathToFileURL(github).href,
      },
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stderr, /falling back to/);
    assert.deepEqual(readFileSync(join(output, 'codex')), binary);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
