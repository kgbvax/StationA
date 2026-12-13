// config.h — non-secret, compile-time configuration for the M5 Stamp PLC #1
// firmware (m5stamp-hf-ctrl).
//
// The PLC publishes one station integration-model slot:
//
//   muehle/hf/switch   — remote-on relays (relays 3 & 4): PA remote-on, TRX remote-on
//
// Relays 1 and 2 are unused and stay de-energized. See
// docs/m5stamp-hf-ctrl-mqtt-api.md and ../docs/station-integration-model.md §7.1.
#pragma once

// --- slot addressing (site/station/slot) -------------------------------------
#define SITE "muehle"
#define SWITCH_SLOT "hf/switch"

// Full topic base (no leading slash — station convention).
#define SWITCH_BASE SITE "/" SWITCH_SLOT     // muehle/hf/switch

// --- relay map (M5StamPLC relay channels are 0-indexed 0..3) -----------------
// Relay numbering in the docs is 1-based; subtract 1 for the library channel.
//   relay 1 = unused       → channel 0   (never energized)
//   relay 2 = unused       → channel 1   (never energized)
//   relay 3 = PA remote-on → channel 2
//   relay 4 = TRX remote-on→ channel 3
#define RELAY_PA_REMOTE 2
#define RELAY_TRX_REMOTE 3

// --- MQTT ------------------------------------------------------------------
// PubSubClient's default buffer is too small for the retained /meta with an
// expose block; bump it before connect() (the LWT is set before connect).
#define MQTT_BUFFER_SIZE 4096
// PubSubClient handles ONE inbound packet per loop() call; drain up to this
// many per main-loop pass.
#define MQTT_DRAIN_MAX 16
#define MQTT_KEEPALIVE_S 30

// Bounded reconnect (defect D6): a silent broker must not stall the main loop
// (buttons, LCD). PubSubClient::connect blocks in two places — the TCP SYN wait
// (ESP32 WiFiClient default: 3000 ms) and the CONNACK wait (PubSubClient
// default: 15 s). Both are shrunk here, and SlotMqtt::loop() rate-limits
// attempts. Worst-case single-pass stall ≈ MQTT_CONNECT_TIMEOUT_MS + 1 s.
#define MQTT_CONNECT_TIMEOUT_MS   150  // TCP SYN wait per attempt, ms
#define MQTT_CONNACK_TIMEOUT_S    1    // CONNACK wait, whole seconds (PubSubClient floor)
#define MQTT_RECONNECT_BACKOFF_MS 1000 // min spacing between connect attempts

// Re-publish cadence for retained /meta (birth cert) on a quiet bus — the
// broker retains it, so this is only a safety net, not the primary path.
#define META_REFRESH_MS 300000

// --- local display / buttons -----------------------------------------------
// The M5 Stamp PLC has a 240x135 LCD and three front-panel buttons (A/B/C), one
// screen column over each: A = unused (blank), B = PA power, C = TRX power.
// See src/ui.h.
//
// ui::paint repaints only the parts of the screen that changed, so a fast check
// cadence costs nothing while the state is steady and a button press shows at once.
#define UI_REFRESH_MS      100   // display state check cadence, ms
#define UI_BTN_DEBOUNCE_MS 150   // minimum time between button actions, ms
// The LCD controller can lose its orientation register while the ESP32 keeps
// running (seen 2026-12-09: the landscape layout drawn in portrait after the PA
// relay switched). The firmware re-sends the orientation at this cadence. The
// write is invisible when nothing is wrong.
#define UI_PANEL_REASSERT_MS 2000
// Full repaint cadence, ms. Clears any wrongly drawn pixels after a glitch.
#define UI_FULL_REPAINT_MS 60000

// --- main loop cadence -------------------------------------------------------
// The loop polls WiFi/MQTT and the buttons at ~20 Hz. This is more than
// enough for human-scale button toggles and MQTT keepalives, while letting the
// CPU/SoC idle between iterations (no tight spin).
#define LOOP_DELAY_MS      50

// Firmware version (git describe), injected by tools/fw_version.py.
#ifndef FW_VERSION
#define FW_VERSION "unknown"
#endif
