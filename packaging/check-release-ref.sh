#!/bin/bash
set -euo pipefail

if [[ $# != 3 ]]; then
    echo "Usage: check-release-ref.sh CHANNEL TAG COMMIT" >&2
    exit 2
fi

channel=$1
tag=$2
commit=$3
if [[ ! $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)?(\+[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)?$ ]]; then
    echo "Dispatch from an existing v-prefixed Semantic Versioning tag." >&2
    exit 1
fi
prerelease=${BASH_REMATCH[4]#-}
IFS=. read -ra identifiers <<< "$prerelease"
for identifier in "${identifiers[@]}"; do
    if [[ $identifier =~ ^0[0-9]+$ ]]; then
        echo "Numeric prerelease identifiers cannot have leading zeroes." >&2
        exit 1
    fi
done

case "$channel" in
    stable)
        if [[ -n $prerelease ]]; then
            echo "Stable releases require a version without a prerelease identifier." >&2
            exit 1
        fi
        branch=main
        ;;
    beta|development)
        if [[ -z $prerelease ]]; then
            echo "Beta and development releases require a prerelease version." >&2
            exit 1
        fi
        branch=development
        ;;
    *)
        echo "Unknown release channel." >&2
        exit 1
        ;;
esac

if [[ ! $commit =~ ^[a-f0-9]{40}$ || $(git rev-parse --verify "refs/tags/$tag^{commit}") != "$commit" ]]; then
    echo "The release tag must point to the checked-out commit." >&2
    exit 1
fi
if ! git merge-base --is-ancestor "$commit" "refs/remotes/origin/$branch"; then
    echo "The release commit must be in the history of $branch." >&2
    exit 1
fi
if ! git merge-base --is-ancestor refs/remotes/origin/main "$commit"; then
    echo "The release commit must fast-forward main." >&2
    exit 1
fi
if ! git show "$commit:CHANGELOG.md" | awk -v heading="## ${tag#v}" '
    $0 == heading { matches++; section = 1; next }
    /^##[[:space:]]/ { section = 0 }
    section && /[^[:space:]]/ { entries++ }
    END { exit !(matches == 1 && entries > 0) }
'; then
    echo "The release commit must include a changelog entry for ${tag#v}." >&2
    exit 1
fi
printf '%s\n' "$branch"
