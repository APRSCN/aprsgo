#!/usr/bin/env bash
# Print a release body from the tag annotation or the changes since the last
# stable release. Read Git history only from the checked-out server repository.
set -euo pipefail
version=${1:?missing version}
codename=${2:?missing codename}
library_sha=${3:?missing aprsutils commit}
image=${4:?missing container image}
repo="https://github.com/${GITHUB_REPOSITORY:-APRSCN/aprsgo}"
tag=${GITHUB_REF_NAME:-$version}
previous=$(git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' \
  --match '[0-9]*.[0-9]*.[0-9]*' --exclude '*-*' HEAD^ 2>/dev/null || true)
annotation=$(git for-each-ref --format='%(if)%(tag)%(then)%(contents:subject)%0a%0a%(contents:body)%(end)' "refs/tags/$tag")

printf '## APRSGo %s "%s"\n\n' "$version" "$codename"
if [[ -n $annotation ]]; then
  printf '%s\n\n' "$annotation"
else
  git log --no-merges --format='%s (%h)' "${previous:+$previous..}HEAD" | awk '
    {
      section = "Improved"
      if ($0 ~ /^fix(\([^)]*\))?: /) section = "Fixed"
      if ($0 ~ /^[a-z]+(\([^)]*\))?!: /) section = "Notes for API consumers"
      sub(/^[a-z]+(\([^)]*\))?!?: /, "")
      notes[section] = notes[section] "- " $0 "\n"
    }
    END {
      split("Improved|Fixed|Notes for API consumers", sections, /[|]/)
      for (i = 1; i <= 3; i++) {
        name = sections[i]
        if (notes[name]) printf "### %s\n\n%s\n", name, notes[name]
      }
    }'
fi
printf '### Notes for operators\n\n'
printf -- "- Download \`aprsgo-%s-<platform>-<arch>\` (\`.exe\` on Windows) and verify it against \`SHA256SUMS\`.\n" "$version"
printf -- "- Pull the Linux image with \`docker pull %s:%s\`. See the [configuration reference](%s/blob/%s/README.md#environment-variables).\n" "$image" "$version" "$repo" "$tag"
printf -- '- Built with [aprsutils %s](https://github.com/APRSCN/aprsutils/commit/%s).\n' "${library_sha:0:12}" "$library_sha"
if [[ -n $previous ]]; then
  printf '\n[Full changelog](%s/compare/%s...%s)\n' "$repo" "$previous" "$tag"
fi
