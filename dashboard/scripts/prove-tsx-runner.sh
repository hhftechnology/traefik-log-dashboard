#!/usr/bin/env bash
# Proves that the component runner really executes .test.tsx files: a
# deliberately failing component test must turn `pnpm run test:components`
# red, and the run must be green again once it is gone.
#
# The failing file is written to a scratch folder inside src/ (ignored by git)
# and always removed, also when the script is interrupted. It is never
# committed.
#
# Usage, from dashboard/: bash scripts/prove-tsx-runner.sh
# Exit status: 0 when the red and green runs both came out as expected.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
scratch="src/__tsx-runner-proof__"
if [ -e "$scratch" ]; then
	echo "prove-tsx-runner: $scratch already exists; remove it first" >&2
	exit 2
fi
trap 'rm -rf "$scratch"' EXIT INT TERM
mkdir -p "$scratch"
cat >"$scratch/deliberate-failure.test.tsx" <<'TSX'
import { expect, it } from 'vitest';
import { render } from 'vitest-browser-react';

it('fails on purpose to prove TSX component tests run', async () => {
  const screen = await render(<p>synthetic proof</p>);
  await expect.element(screen.getByText('synthetic proof')).toBeVisible();
  expect('rendered').toBe('this assertion fails on purpose');
});
TSX

echo "== red run: the deliberate failure must fail test:components"
set +e
pnpm run test:components
red=$?
set -e
if [ "$red" -eq 0 ]; then
	echo "prove-tsx-runner: FAIL, test:components passed with a failing .test.tsx in src/" >&2
	exit 1
fi
echo "== red run exited $red, as expected"

rm -rf "$scratch"
echo "== green run: without the deliberate failure test:components must pass"
pnpm run test:components
echo "prove-tsx-runner: PASS (red run exit $red, green run exit 0)"
