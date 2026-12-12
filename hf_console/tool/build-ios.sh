#!/usr/bin/env bash
set -euo pipefail

# Build a self-signed sideload IPA for hf_console on iPhone.
#
# Signing: the project commits the team ID (DEVELOPMENT_TEAM 8SXNY6X74V) of the
# Runner and LiveActivityExtension targets, with automatic signing. A team ID is
# not a secret. The push entitlement of the 75AUTO card needs a paid account.
# To sign with another team, change DEVELOPMENT_TEAM of both targets in Xcode
# and do not commit that change.
#
# Produces: build/ios/ipa/hf_console.ipa

cd "$(dirname "$0")/.."

echo "==> quality gate (analyze + test)"
./tool/prebuild.sh

echo "==> regenerate launcher icons (idempotent)"
dart run flutter_launcher_icons || true

echo "==> flutter build ipa --release (development export for sideloading)"
# --export-method=development: signs with the Xcode-managed development
# profile so the IPA installs on your own device via sideload. The default
# (app-store) needs an "iOS Distribution" cert a free Apple ID lacks.
flutter build ipa --release --export-method=development

IPA="build/ios/ipa/hf_console.ipa"
if [[ ! -f "$IPA" ]]; then
  echo "✕ IPA export failed — $IPA not produced." >&2
  echo "  Common cause: no valid development provisioning profile. Re-check" >&2
  echo "  Xcode → Runner → Signing & Capabilities (Team + 'Automatically manage signing')." >&2
  exit 1
fi

echo "==> IPA ready: $IPA ($(du -h "$IPA" | cut -f1))"
echo "    Install via Xcode → Devices and Simulators, or:"
echo "    ios-deploy --bundle $IPA"