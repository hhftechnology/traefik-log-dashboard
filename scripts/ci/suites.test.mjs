// Checks that the CI workflows run every required suite and follow the
// pipeline rules. Built-ins only; the workflows are read line by line.
//
//   node --test scripts/ci/suites.test.mjs
//
// It checks that:
//   - the go job's module matrix lists every Go module in the repository,
//   - the web job runs each required dashboard script,
//   - the images job builds both images for each of their platforms without
//     pushing and scans every build, and the gate checks every scan report,
//   - the deps and secrets jobs run the floors, audit, license and secret
//     checks with nothing ignored,
//   - every uses: is a local workflow or a full commit SHA with a # vX.Y.Z
//     comment, and every checkout keeps no credentials (and, in checks.yml,
//     checks out the revision it was given),
//   - checks.yml reads no secret, asks for no write access and pushes
//     nothing, and in main.yml only the dev candidate jobs do, each only on
//     a push to dev-dashboard, and the release job asks for write access
//     only on a push to main, after the checks, and passes on only the two
//     Docker Hub secrets that release.yml declares,
//   - release.yml builds and pushes nothing: it re-tags by digest through
//     scripts/release.mjs, one run at a time, in the release environment,
//   - main.yml cancels superseded pull request and dev-dashboard runs and
//     never cancels a run on main, and runs the checks on a dev-dashboard
//     push through dev-build with publish: true,
//   - the dev candidate builds both images for the three platforms once,
//     pushes them by dev-<sha> to both registries with an SBOM and max
//     provenance, scans every platform and records each digest, cli-dist
//     builds and attests the 11 CLI targets, and publish-dev moves the
//     dev-dashboard tags through scripts/ci/publish-dev.sh,
//   - the gate job waits for every other job,
//   - every suite in scripts/check-pending.txt is really still missing.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..', '..');
const read = (path) => readFileSync(join(root, path), 'utf8');
const exists = (path) => existsSync(join(root, path));

const MAIN = '.github/workflows/main.yml';
const CHECKS = '.github/workflows/checks.yml';
const WEB_SCRIPTS = ['type-check', 'lint', 'test:unit', 'test:components', 'build', 'test:e2e'];
const PLATFORMS = {
  agent: ['linux/amd64', 'linux/arm64', 'linux/arm/v7'],
  // The v4 dashboard (Go server and web app) has no Node runtime and builds
  // for every platform the agent does.
  'dashboard-v4': ['linux/amd64', 'linux/arm64', 'linux/arm/v7'],
};
// The jobs in main.yml that build and publish the dev candidate.
const PUBLISH_JOBS = ['candidate', 'cli-dist', 'publish-dev'];
const DEV_PUSH = "if: github.event_name == 'push' && github.ref == 'refs/heads/dev-dashboard'";
const MAIN_PUSH = "if: github.event_name == 'push' && github.ref == 'refs/heads/main'";
const RELEASE = '.github/workflows/release.yml';
const CLI_TARGETS = [
  'linux/amd64', 'linux/arm64', 'linux/arm/7', 'linux/386',
  'darwin/amd64', 'darwin/arm64', 'freebsd/amd64', 'freebsd/arm64',
  'windows/amd64', 'windows/arm64', 'windows/386',
];

// Returns { id: [lines] } for every job under the top-level jobs: key.
function jobs(text) {
  const lines = text.split('\n');
  const start = lines.findIndex((line) => line === 'jobs:');
  assert.notEqual(start, -1, 'the workflow has no top-level jobs: key');
  const found = {};
  let current = null;
  for (const line of lines.slice(start + 1)) {
    const key = /^ {2}([A-Za-z0-9_-]+):\s*$/.exec(line);
    if (key) {
      current = key[1];
      found[current] = [];
    } else if (/^#/.test(line)) {
      continue;
    } else if (/^\S/.test(line)) {
      break;
    } else if (current) {
      found[current].push(line);
    }
  }
  return found;
}

// Splits a job's lines into steps, each starting at its "- " line.
function steps(lines) {
  const out = [];
  for (const line of lines) {
    if (/^ {6}- /.test(line)) out.push([line]);
    else if (out.length && (/^ {8}/.test(line) || line.trim() === '')) out.at(-1).push(line);
  }
  return out;
}

// A step may be limited to one matrix entry or run after a failure; any
// other if: could switch a required command off.
const ALLOWED_IF = /^(always\(\)|failure\(\)|matrix\.[a-z]+ == '[a-z0-9-]+')$/;

// Returns the commands a job always runs: the run: text of every step whose
// if: is absent or allowed, without shell comments.
function commands(lines) {
  const out = [];
  for (const step of steps(lines)) {
    const condition = step.map((l) => /^ {6}(?:- | {2})if: (.*)$/.exec(l)).find(Boolean);
    if (condition && !ALLOWED_IF.test(condition[1].trim())) continue;
    const start = step.findIndex((l) => /^ {6}(?:- | {2})run:/.test(l));
    if (start === -1) continue;
    const inline = step[start].replace(/^.*?run:\s*/, '');
    const body = inline === '|' ? step.slice(start + 1).filter((l) => /^ {10}/.test(l)) : [inline];
    out.push(...body.map((l) => l.replace(/(^|\s)#.*$/, '').trim()).filter(Boolean));
  }
  return out.join('\n');
}

function goModules(dir = root) {
  const found = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (['.git', 'node_modules', 'vendor', '.agents'].includes(entry.name)) continue;
    const path = join(dir, entry.name);
    if (entry.isDirectory()) found.push(...goModules(path));
    else if (entry.name === 'go.mod') found.push(relative(root, dir));
  }
  return found.sort();
}

function listValue(lines, key) {
  const line = lines.find((l) => new RegExp(`^\\s+${key}:\\s*\\[`).test(l));
  assert.ok(line, `no ${key}: [...] list`);
  return line.replace(/^.*\[/, '').replace(/\].*$/, '').split(',').map((v) => v.trim()).filter(Boolean);
}

test('both workflows exist and checks.yml is a reusable workflow', () => {
  assert.ok(exists(MAIN), `${MAIN} is missing`);
  assert.ok(exists(CHECKS), `${CHECKS} is missing`);
  const checks = read(CHECKS);
  assert.match(checks, /^ {2}workflow_call:/m, 'checks.yml is not called with workflow_call');
  assert.doesNotMatch(checks, /^ {2}(pull_request|push|pull_request_target|workflow_run):/m,
    'checks.yml must only run when main.yml calls it');
  assert.match(checks, /^ {6}revision:/m, 'checks.yml has no revision input');
  assert.match(checks, /^ {6}publish:/m, 'checks.yml has no publish input');
});

test('the go job covers every Go module', () => {
  const go = jobs(read(CHECKS)).go;
  assert.ok(go, 'checks.yml has no go job');
  const matrix = listValue(go, 'module');
  for (const module of goModules()) {
    assert.ok(matrix.includes(module), `Go module ${module} is not in the go matrix ${JSON.stringify(matrix)}`);
  }
  const text = commands(go);
  for (const command of ['go mod verify', 'go mod tidy -diff', 'gofmt -l', 'go vet ./...', 'golangci-lint run',
    'go test -race -shuffle=on', 'govulncheck ./...', 'go build -trimpath ./...', '-fuzztime=30s']) {
    assert.ok(text.includes(command), `the go job does not run ${command}`);
  }
  for (const target of CLI_TARGETS) {
    assert.ok(text.includes(target), `the CLI cross-build does not list ${target}`);
  }
});

test('the web job runs every required dashboard script', () => {
  const web = jobs(read(CHECKS)).web;
  assert.ok(web, 'checks.yml has no web job');
  const text = commands(web);
  assert.ok(text.includes('pnpm install --frozen-lockfile'), 'the web job does not install from the lockfile');
  for (const script of WEB_SCRIPTS) {
    assert.ok(new RegExp(`run-suite\\.sh web:${script.replace(':', '\\:')}$`, 'm').test(text),
      `the web job does not run ${script}`);
  }
});

test('the images job builds and scans both images for each of their platforms without pushing', () => {
  const all = jobs(read(CHECKS));
  const images = all.images;
  assert.ok(images, 'checks.yml has no images job');
  const text = images.join('\n');
  assert.match(text, /if: \$\{\{ !inputs\.publish \}\}/, 'the images job does not depend on the publish input');
  const built = [];
  let component = null;
  for (const line of images) {
    const name = line.match(/^\s*- component: (\S+)$/);
    if (name) component = name[1];
    const platform = line.match(/^\s*platform: (\S+)$/);
    if (platform && component) built.push(`${component} ${platform[1]}`);
  }
  const want = Object.entries(PLATFORMS).flatMap(([name, platforms]) => platforms.map((p) => `${name} ${p}`));
  assert.deepEqual(built.sort(), want.sort(), 'the images matrix does not list each component and platform once');
  assert.doesNotMatch(text, /push:\s*(true|\$\{\{)|type=registry|push=true/, 'the images job pushes');
  assert.match(text, /scripts\/ci\/scan-image\.sh/, 'the images job does not scan the build');
  assert.doesNotMatch(text, /continue-on-error/, 'a failed scan must fail the job');
  const gate = all.gate.join('\n');
  for (const report of want.map((entry) => entry.replace(' linux/', '-').replace('/v7', 'v7').replace('/', ''))) {
    assert.ok(gate.includes(report), `the gate does not check the ${report} scan report`);
  }
});

test('the deps and secrets jobs check every project with nothing ignored', () => {
  const all = jobs(read(CHECKS));
  const deps = all.deps?.join('\n') ?? '';
  assert.ok(deps, 'checks.yml has no deps job');
  for (const script of ['floors.mjs', 'audit.mjs', 'licenses.mjs']) {
    assert.ok(deps.includes(`scripts/ci/${script}`), `the deps job does not run ${script}`);
  }
  const projects = deps.match(/^\s*PROJECTS: (.*)$/m)?.[1].trim().split(/\s+/) ?? [];
  for (const project of ['dashboard', 'tests/baseline/capture']) {
    assert.ok(projects.includes(project), `the deps job does not check ${project}`);
  }
  assert.match(deps, /pnpm install --frozen-lockfile/);
  const secrets = all.secrets?.join('\n') ?? '';
  assert.ok(secrets, 'checks.yml has no secrets job');
  assert.match(secrets, /gitleaks git /);
  assert.match(secrets, /gitleaks dir /);
  assert.equal(secrets.match(/--ignore-gitleaks-allow --gitleaks-ignore-path "\$empty"/g)?.length, 2,
    'gitleaks must read no ignore file and honour no inline allow');
  for (const file of ['.trivyignore', '.trivyignore.yaml', '.gitleaksignore', '.gitleaks.toml']) {
    assert.ok(!exists(file), `${file} must not exist`);
  }
});

test('every action is pinned to a full commit SHA with its version', () => {
  for (const file of [MAIN, CHECKS]) {
    for (const line of read(file).split('\n').filter((l) => /^\s*(- )?uses:/.test(l))) {
      const uses = line.replace(/^\s*(- )?uses:\s*/, '');
      if (uses.startsWith('./')) continue;
      assert.match(uses, /^[\w.-]+\/[\w./-]+@[0-9a-f]{40} # v\d+\.\d+\.\d+$/, `${file}: ${uses}`);
    }
  }
});

test('every checkout keeps no credentials and checks.yml checks out its revision', () => {
  for (const file of [MAIN, CHECKS]) {
    for (const [id, lines] of Object.entries(jobs(read(file)))) {
      for (const step of steps(lines).filter((s) => s.join('\n').includes('uses: actions/checkout@'))) {
        const text = step.join('\n');
        assert.match(text, /persist-credentials: false/, `${file} ${id}: checkout keeps credentials`);
        if (file === CHECKS) {
          assert.match(text, /ref: \$\{\{ inputs\.revision \}\}/, `${file} ${id}: checkout ignores the revision`);
        }
      }
    }
  }
});

test('no secret, write permission or push outside the dev candidate jobs', () => {
  const main = jobs(read(MAIN));
  for (const id of PUBLISH_JOBS) {
    assert.ok(main[id], `main.yml has no ${id} job`);
    assert.ok(main[id].includes(`    ${DEV_PUSH}`), `main.yml ${id} does not run on a dev-dashboard push alone`);
  }
  const release = main.release.join('\n');
  assert.ok(main.release.includes(`    ${MAIN_PUSH}`), 'main.yml release does not run on a main push alone');
  assert.match(release, /needs: checks/);
  assert.match(release, /uses: \.\/\.github\/workflows\/release\.yml/);
  assert.doesNotMatch(release, /steps:/, 'main.yml release runs steps itself');
  // An environment secret is empty in a called workflow unless the caller
  // passes it on, so every secret release.yml reads must be passed by name.
  const wanted = [...new Set([...read(RELEASE).matchAll(/\$\{\{ secrets\.(\w+) \}\}/g)].map((m) => m[1]))]
    .filter((name) => name !== 'GITHUB_TOKEN').sort();
  const passed = [...release.matchAll(/^ {6}(\w+): \$\{\{ secrets\.\1 \}\}$/gm)].map((m) => m[1]).sort();
  assert.deepEqual(passed, ['DOCKERHUB_TOKEN', 'DOCKERHUB_USERNAME']);
  assert.deepEqual(wanted, passed, 'release.yml reads a secret that main.yml does not pass on');
  assert.equal(release.match(/\bsecrets\./g).length, passed.length, 'main.yml release reads another secret');
  const mainRest = Object.entries(main).filter(([id]) => !PUBLISH_JOBS.includes(id) && id !== 'release')
    .map(([, l]) => l.join('\n')).join('\n');
  const header = read(MAIN).split('\njobs:\n')[0];
  for (const [file, text] of [[MAIN, `${header}\n${mainRest}`], [CHECKS, read(CHECKS)]]) {
    assert.doesNotMatch(text, /\$\{\{[^}]*\bsecrets\b/, `${file} reads a secret`);
    assert.doesNotMatch(text, /secrets:\s*inherit/, `${file} passes secrets on`);
    assert.doesNotMatch(text, /:\s*write\b|write-all/, `${file} asks for write access`);
    assert.doesNotMatch(text, /\bpull_request_target\b|\bworkflow_run\b/, `${file} uses a privileged trigger`);
    assert.doesNotMatch(text, /docker\/login-action|docker push|continue-on-error/, `${file} logs in, pushes or ignores a failure`);
    assert.match(text, /^permissions:\n {2}contents: read$/m, `${file} has no read-only top-level permissions`);
  }
  assert.doesNotMatch(main['cli-dist'].join('\n'), /secrets|packages: write/, 'cli-dist needs no secret or registry access');
});

test('the dev candidate is built once, pushed to both registries, scanned and recorded', () => {
  const main = jobs(read(MAIN));
  const candidate = main.candidate.join('\n');
  assert.match(candidate, /needs: dev-build/);
  assert.match(candidate, /environment: dev-candidates/);
  assert.match(candidate, /fetch-depth: 0/);
  assert.match(candidate, /node scripts\/version\.mjs --source "\$SOURCE"/);
  assert.match(candidate, /RELEASE_ALLOW_MAJOR: \$\{\{ vars\.RELEASE_ALLOW_MAJOR \}\}/);
  assert.match(candidate, /platforms: linux\/amd64,linux\/arm64,linux\/arm\/v7/);
  assert.match(candidate, /provenance: mode=max/);
  assert.match(candidate, /sbom: true/);
  assert.match(candidate, /docker\.io\/hhftechnology\/\$\{\{ matrix\.image \}\}:dev-\$\{\{ github\.sha \}\}/);
  assert.match(candidate, /ghcr\.io\/hhftechnology\/\$\{\{ matrix\.image \}\}:dev-\$\{\{ github\.sha \}\}/);
  assert.doesNotMatch(candidate, /:latest|:stable|cache-from|cache-to/, 'the candidate moves a release tag or reads a build cache');
  for (const image of ['traefik-log-dashboard-agent', 'traefik-log-dashboard']) {
    assert.match(candidate, new RegExp(`image: ${image}$`, 'm'), `the candidate does not build ${image}`);
  }
  assert.match(candidate, /target: v4/, 'the dashboard candidate is not the v4 image');
  const text = commands(main.candidate);
  for (const arch of ['amd64', 'arm64', 'armv7']) assert.ok(text.includes(`"${arch}=`), `the ${arch} image is not scanned`);
  assert.ok(text.includes('scripts/ci/scan-image.sh'), 'the candidate is not scanned');
  assert.ok(text.includes('for registry in docker.io ghcr.io'), 'both registries are not checked');
  assert.ok(text.includes('version)'), 'the image version is not checked');
  assert.ok(text.includes('echo "$COMPONENT $DIGEST $TAG"'), 'the digest line is not written');
  assert.match(candidate, /name: digest-\$\{\{ matrix\.component \}\}/);
  assert.match(candidate, /retention-days: 90/);

  const cli = main['cli-dist'].join('\n');
  assert.match(cli, /make -C cli build-all VERSION="\$VERSION"/);
  assert.match(cli, /-ne 11/);
  assert.match(cli, /sha256sum --check --strict SHA256SUMS/);
  assert.match(cli, /uses: actions\/attest-build-provenance@[0-9a-f]{40} # v4\.2\.2/);
  assert.match(cli, /name: cli-dist/);

  const publish = main['publish-dev'].join('\n');
  assert.match(publish, /needs: \[candidate, cli-dist\]/);
  assert.match(publish, /timeout-minutes: 10/);
  assert.match(publish, /bash scripts\/ci\/publish-dev\.sh "\$RUNNER_TEMP\/digests"/);

  const devBuild = main['dev-build'].join('\n');
  assert.ok(main['dev-build'].includes(`    ${DEV_PUSH}`), 'dev-build does not run on a dev-dashboard push alone');
  assert.match(devBuild, /uses: \.\/\.github\/workflows\/checks\.yml/);
  assert.match(devBuild, /publish: true/);
  assert.ok(main.checks.includes("    if: github.event_name == 'pull_request' || github.ref == 'refs/heads/main'"),
    'the plain checks still run on a dev-dashboard push');
  assert.ok(!exists('.github/workflows/build-and-publish.yml'), 'the old publishing workflow is back');
  for (const file of readdirSync(join(root, '.github/workflows'))) {
    const on = read(`.github/workflows/${file}`).split('\njobs:')[0];
    assert.doesNotMatch(on, /^\s+tags:/m, `${file} runs on a tag push`);
  }
});

test('release.yml only re-tags tested images, one run at a time', () => {
  const text = read(RELEASE);
  const on = text.split('\njobs:')[0];
  assert.match(on, /^on:\n {2}workflow_call:\n {4}secrets:\n(?: {6}\w+:\n {8}required: true\n)+\n/m, 'release.yml has a trigger of its own');
  const job = jobs(text).release.join('\n');
  assert.match(job, /environment: release/);
  assert.match(job, /group: release-main\n\s+cancel-in-progress: false/);
  assert.match(job, /node scripts\/release\.mjs/);
  assert.match(job, /PROMOTE_IMAGES: 'true'/);
  const code = text.split('\n').filter((line) => !/^\s*#/.test(line)).join('\n');
  assert.doesNotMatch(code, /build-push-action|docker (build|push)|buildx build|imagetools create|make |go build|pnpm/,
    'release.yml builds or writes images itself');
  assert.match(text, /sha512sum --check --strict/, 'git-cliff is not checked');
  const script = read('scripts/release.mjs');
  // Every docker call in the release script is imagetools inspect or create.
  const calls = [...script.matchAll(/docker\(\[([^\]]*)\]/g)].map((m) => m[1]);
  assert.ok(calls.length >= 2, 'release.mjs makes no docker call');
  for (const call of calls) assert.match(call, /^'buildx', 'imagetools', '(inspect|create)'/, `release.mjs runs docker ${call}`);
});

test('main.yml routes events and cancels only superseded runs', () => {
  const text = read(MAIN);
  assert.match(text, /^ {2}pull_request:\n {4}branches: \[dev-dashboard, main\]$/m);
  assert.match(text, /^ {2}push:\n {4}branches: \[dev-dashboard, main\]$/m);
  assert.match(text, /group: build-\$\{\{ github\.workflow \}\}-\$\{\{ github\.ref \}\}/);
  assert.match(text,
    /cancel-in-progress: \$\{\{ github\.event_name == 'pull_request' \|\| github\.ref == 'refs\/heads\/dev-dashboard' \}\}/);
  assert.doesNotMatch(text, /queue:/);
  const checks = jobs(text).checks?.join('\n') ?? '';
  assert.match(checks, /uses: \.\/\.github\/workflows\/checks\.yml/);
  assert.match(checks, /revision: \$\{\{ github\.sha \}\}/);
});

test('the gate job waits for every other job', () => {
  const all = jobs(read(CHECKS));
  assert.ok(all.gate, 'checks.yml has no gate job');
  const needs = listValue(all.gate, 'needs');
  for (const id of Object.keys(all).filter((id) => id !== 'gate')) {
    assert.ok(needs.includes(id), `gate does not wait for ${id}`);
  }
  assert.match(all.gate.join('\n'), /if: always\(\)/);
});

test('every pending suite is still missing', () => {
  const pkg = JSON.parse(read('dashboard/package.json'));
  const lines = read('scripts/check-pending.txt').split('\n').filter((l) => l.trim() && !l.trim().startsWith('#'));
  for (const line of lines) {
    const [suite, owner] = line.split('|').map((part) => part.trim());
    assert.match(owner ?? '', /^T\d+\.\d+\b/, `${suite} names no owning change`);
    if (suite.startsWith('web:')) {
      assert.equal(pkg.scripts?.[suite.slice(4)], undefined, `${suite} exists now; remove it from scripts/check-pending.txt`);
    } else if (suite === 'contract:check') {
      assert.ok(!exists('scripts/check-contract.sh'), 'the contract check exists now; remove it from scripts/check-pending.txt');
    } else {
      assert.fail(`unknown pending suite ${suite}`);
    }
  }
});
