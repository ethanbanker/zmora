#!/usr/bin/env bash
# After the night is put somewhere: the address serves this copy's night.css, and the
# sign-in page has no night. Usage: accept/night-smoke.sh URL
set -euo pipefail
cd "$(dirname "$0")/.."
url=${1:?the address}
login=$(curl -fsS "$url/login")
if grep -q 'class="night"' <<<"$login"; then echo "the sign-in page has the night"; exit 1; fi
at=$(grep -o '/[^"]*ui\.css[^"]*' <<<"$login" | head -1 | sed 's/ui\.css/night.css/')
[ -n "$at" ] || { echo "no stylesheet on the sign-in page"; exit 1; }
want=$(sha256sum < internal/daemon/web/ui/night.css)
got=$(curl -fsS "$url$at" | sha256sum)
[ "$want" = "$got" ] || { echo "$url$at is not this night.css"; exit 1; }
echo "$url serves this night.css, and the sign-in page has none"
