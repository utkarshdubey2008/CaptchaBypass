#!/usr/bin/env bash
# fetch-fixtures.sh pulls the public sample captcha images used by the image
# family tests into testdata/external/.
#
# The files are another vendor's sample assets, so they are fetched on demand
# and kept out of the repository and out of the release tarball. Tests that use
# them skip when the cache is absent, which means a fresh clone stays green
# without the download.
#
# Usage:
#   scripts/fetch-fixtures.sh            # fetch anything missing
#   scripts/fetch-fixtures.sh --force    # refetch everything
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
dest="$root/testdata/external"
source_base="https://raw.githubusercontent.com/2captcha/2captcha-php/master"

force=0
case "${1:-}" in
--force) force=1 ;;
-h | --help)
  sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
  exit 0
  ;;
"") ;;
*)
  echo "unknown argument: $1" >&2
  exit 2
  ;;
esac

command -v curl >/dev/null || {
  echo "curl is required" >&2
  exit 1
}

# A flat name per file, so a decoded fixture is easy to identify in a failure.
manifest=(
  "normal.jpg=examples/images/normal.jpg"
  "normal_2.jpg=examples/images/normal_2.jpg"
  "canvas.jpg=examples/images/canvas.jpg"
  "canvas_hint.jpg=examples/images/canvas_hint.jpg"
  "grid.jpg=examples/images/grid.jpg"
  "grid_2.jpg=examples/images/grid_2.jpg"
  "grid_hint.jpg=examples/images/grid_hint.jpg"
  "rotate.jpg=examples/images/rotate.jpg"
  "rotate_2.jpg=examples/images/rotate_2.jpg"
  "rotate_3.jpg=examples/images/rotate_3.jpg"
  "vk.jpg=examples/images/vk.jpg"
  "drag_background.jpeg=examples/resources/drag_and_drop/background.jpeg"
  "drag_piece1.jpeg=examples/resources/drag_and_drop/image1.jpeg"
  "drag_piece2.jpeg=examples/resources/drag_and_drop/image2.jpeg"
  "temu_body.png=examples/resources/temu/body.png"
  "temu_part1.png=examples/resources/temu/part1.png"
  "temu_part2.png=examples/resources/temu/part2.png"
  "temu_part3.png=examples/resources/temu/part3.png"
)

mkdir -p "$dest"
fetched=0
skipped=0

for row in "${manifest[@]}"; do
  name=${row%%=*}
  path=${row#*=}
  target="$dest/$name"

  if [[ -s $target && $force -eq 0 ]]; then
    skipped=$((skipped + 1))
    continue
  fi

  if ! curl -fsSL --retry 2 --max-time 30 -o "$target.part" "$source_base/$path"; then
    echo "failed: $path" >&2
    rm -f "$target.part"
    exit 1
  fi
  mv "$target.part" "$target"
  fetched=$((fetched + 1))
  printf '  %-24s %8s bytes\n' "$name" "$(wc -c <"$target" | tr -d ' ')"
done

echo "fixtures: $fetched fetched, $skipped already present -> $dest"
