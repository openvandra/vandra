#!/usr/bin/env bash
# Keep bin/nsh and its matching runtimes together. Digests are for v0.8.1.
set -euo pipefail
case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    asset=nsh-linux-x86_64.tar.gz
    digest=3c75ac3c33a3e1b589a920e7c13899b412e403387e4882f9ebca5d73a144b076
    ;;
  Darwin-arm64)
    asset=nsh-macos-arm64.tar.gz
    digest=9ecbf28fb7ecca8793c07adda622df5aaed51bf16bdd148c98738750f2f12c55
    ;;
  *) echo "Unsupported native CI platform" >&2; exit 1 ;;
esac
cd "$RUNNER_TEMP"
curl -fLsS --retry 3 -o "$asset" "https://github.com/longbridge/nsh/releases/download/v0.8.1/$asset"
echo "$digest  $asset" | shasum -a 256 -c -
tar -xzf "$asset"
"$RUNNER_TEMP/nsh/bin/nsh" --version
echo "$RUNNER_TEMP/nsh/bin" >> "$GITHUB_PATH"
