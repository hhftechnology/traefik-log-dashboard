// node --test scripts/install-tags.test.mjs
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { problems, setTags } from './install-tags.mjs';

const root = new URL('../', import.meta.url);
function files() {
  const edited = new Map();
  const read = (file) => edited.get(file) ?? readFileSync(new URL(file, root), 'utf8');
  const write = (file, text) => edited.set(file, text);
  return { read, write, edit: (file, from, to) => write(file, read(file).replace(from, to)) };
}

test('the install files name one release, as its images are tagged', () => {
  assert.deepEqual(problems(files().read), []);
});

test('a tag without the v is refused wherever it is written', () => {
  for (const [file, from, to] of [
    ['README.md', /TLD_IMAGE_TAG=v/, 'TLD_IMAGE_TAG='],
    ['k8s/kustomization.yaml', /newTag: "v/, 'newTag: "'],
    ['k8s/agent-deployment.yaml', /agent:v/, 'agent:'],
    ['k8s/dashboard-deployment.yaml', /dashboard:v/, 'dashboard:'],
    ['charts/traefik-log-dashboard/Chart.yaml', /appVersion: "v/, 'appVersion: "'],
    ['compose.env.example', /for example v/, 'for example '],
    ['docker-compose.yml', /such as v/, 'such as '],
    ['charts/traefik-log-dashboard/values.schema.json', /such as v/, 'such as '],
  ]) {
    const f = files();
    f.edit(file, from, to);
    const found = problems(f.read);
    assert.equal(found.length, 1, `${file}: ${found}`);
    assert.ok(found[0].startsWith(file));
  }
});

test('a file that names another release, or lost its tag, is refused', () => {
  const f = files();
  f.edit('k8s/agent-deployment.yaml', /agent:v\S+/, 'agent:v9.9.9');
  assert.match(problems(f.read).join(), /different releases/);

  const g = files();
  g.edit('README.md', /TLD_IMAGE_TAG=/, 'TAG=');
  assert.match(problems(g.read).join(), /README\.md: expected 1 image tag/);
});

test('a release is refused until the files name it, and --set writes it everywhere', () => {
  const f = files();
  assert.equal(problems(f.read, 'v9.8.7').length, 7);
  setTags(f.read, f.write, 'v9.8.7');
  assert.deepEqual(problems(f.read, 'v9.8.7'), []);
  assert.match(f.read('charts/traefik-log-dashboard/Chart.yaml'), /^version: 9\.8\.7$/m);
});
