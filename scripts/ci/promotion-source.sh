#!/usr/bin/env bash
# A pull request into main must come from dev-dashboard in this repository:
# every change reaches main through one reviewed promotion pull request.
# CI passes the values through the environment:
#   HEAD_REF            the pull request's source branch
#   HEAD_REPO           the repository the source branch is in (owner/name)
#   GITHUB_REPOSITORY   this repository (owner/name)
# Exit status: 0 allowed, 1 refused, 2 a value is missing.
set -euo pipefail
for name in HEAD_REF HEAD_REPO GITHUB_REPOSITORY; do
	if [ -z "${!name:-}" ]; then
		echo "promotion-source: $name is not set." >&2
		exit 2
	fi
done
if [ "$HEAD_REF" = dev-dashboard ] && [ "$HEAD_REPO" = "$GITHUB_REPOSITORY" ]; then
	echo 'The pull request into main comes from dev-dashboard.'
	exit 0
fi
echo "Pull requests into main come only from dev-dashboard in $GITHUB_REPOSITORY. Open this one against dev-dashboard instead." >&2
exit 1
