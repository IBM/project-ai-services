#!/usr/bin/env bash
# Print the release branch a version tag belongs to: v0.5.0 and v0.5.0-rc.4 give release-0.5.
#
# Images are tagged <branch>-<content hash>, and a release is built from release-<major>.<minor>
# (falling back to main), so every release step needs to know that branch.
#
# Usage: hack/ci/release-branch.sh <version>

set -euo pipefail

version="${1:-}"
if [[ ! "$version" =~ ^v?([0-9]+)\.([0-9]+)\.[0-9]+([-+].*)?$ ]]; then
    echo "release-branch: '$version' is not a version like v0.5.0 or v0.5.0-rc.4" >&2
    exit 2
fi
echo "release-${BASH_REMATCH[1]}.${BASH_REMATCH[2]}"
