# hf_console

A new Flutter project.

## Getting Started

This project is a starting point for a Flutter application.

A few resources to get you started if this is your first Flutter project:

- [Learn Flutter](https://docs.flutter.dev/get-started/learn-flutter)
- [Write your first Flutter app](https://docs.flutter.dev/get-started/codelab)
- [Flutter learning resources](https://docs.flutter.dev/reference/learning-resources)

For help getting started with Flutter development, view the
[online documentation](https://docs.flutter.dev/), which offers tutorials,
samples, guidance on mobile development, and a full API reference.

## 75AUTO from a phone away from home

The phone reaches the station broker over Tailscale. MQTT stays plain TCP on port 1883. WireGuard of Tailscale encrypts the link, and each 75auto command carries an HMAC signature.

1. Install Tailscale on the phone and log in to the station tailnet.
2. Make sure that the broker computer (scmino) is in the tailnet and that mosquitto listens on its Tailscale address, not only on the LAN address.
3. Make sure that the broker ACL lets the phone user read `muehle/hf/auto-op/#` and write `muehle/hf/auto-op/cmd`.
4. In the settings sheet of hf_console, set the broker host to the Tailscale name of the broker computer, for example `scmino`.
5. In the settings sheet, enter the 75auto command key: the 64 hex digits of `remote.key_file` on bwpc. The app keeps it in the secure storage of the phone.
6. Open the 75AUTO page. The console opens on the page that it showed last.

If the phone is not in the tailnet, the page shows LINK DOWN and disables every command.

## License

Copyright © 2026 Ingomar Otter.

Licensed under the GNU Affero General Public License v3.0 or later
(SPDX: `AGPL-3.0-or-later`) — see [LICENSE](LICENSE).
