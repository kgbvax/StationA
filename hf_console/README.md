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

## 75AUTO card on the iPhone

On iOS 17.2 and later, a live 75auto session shows as a card on the lock screen and in the
Dynamic Island. The relay `autopush` on scmino starts and updates the card by push, also
while the app is closed. The app uploads its push tokens to `http://<broker host>:8097`, so
the broker host of the settings must be scmino. A changed broker host reaches the relay at
the next start of the app. To turn the card off, open the iOS settings of the app and turn
off Live Activities.

## License

Copyright © 2026 Ingomar Otter.

Licensed under the GNU Affero General Public License v3.0 or later
(SPDX: `AGPL-3.0-or-later`) — see [LICENSE](LICENSE).
