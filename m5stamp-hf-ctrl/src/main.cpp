// main.cpp — M5 Stamp PLC #1 firmware (m5stamp-hf-ctrl).
//
// The PLC publishes one station integration-model slot:
//
//   muehle/hf/switch   — PA + TRX remote-on relays (relays 3 & 4). Read-write.
//
// Relays 1 and 2 are unused and stay de-energized (relayInit opens them and
// nothing drives them again).
//
// See docs/m5stamp-hf-ctrl-mqtt-api.md and
// ../docs/station-integration-model.md §7.1.

#include <Arduino.h>
#include <ArduinoJson.h>
#include <WiFi.h>
#include <ArduinoOTA.h>

#include "secrets.h"   // gitignored — see secrets.example.h
#include "config.h"
#include "relay.h"     // uses the library global M5StamPLC
#include "mqtt_slot.h"
#include "ui.h"        // front-panel LCD drawing (needs M5GFX, via relay.h)

// ---------------------------------------------------------------------------
// switch slot state (relays 3 & 4 → channels 2 & 3)
// ---------------------------------------------------------------------------
struct SwitchState {
    bool pa;   // PA remote-on relay position (read back)
    bool trx;  // TRX remote-on relay position (read back)
};
SwitchState switchState{false, false};

// PA remote power defaults OFF after a reboot. hf/switch/cmd is ONE retained
// topic holding only the last action, so the first-connect replay would power
// the ACOM back on whenever set_pa on was the last command. On the first
// connect after boot the PLC overwrites the retained intent with set_pa off
// (so a later reconnect cannot replay "on" either) and ignores set_pa on until
// that echo comes back — or PA_BOOT_OFF_GUARD_MS passes, if it never does.
bool paBootOffPending = true;
unsigned long paBootOffMs = 0;
#define PA_BOOT_OFF_GUARD_MS 10000

// The slot instance is defined later (before setup); forward-declare the pointer
// so command handlers can publish immediately after driving a relay.
extern SlotMqtt* gSwitch;

// ---------------------------------------------------------------------------
// forward decls
// ---------------------------------------------------------------------------
static void publishSwitchMeta(SlotMqtt& s);
static void publishSwitchState(SlotMqtt& s);
static void publishSwitchCmd(const char* action, const char* value);
static void handleSwitchCmd(const char* topic, const uint8_t* payload, unsigned int len);
static bool onSwitchConnected();
static void uiInit();
static void uiRender();
static void handleButtons();

// ---------------------------------------------------------------------------
// JSON helpers
// ---------------------------------------------------------------------------
// parseBoolish reads a /cmd `value` that may arrive as a JSON bool or as one of
// two case-insensitive strings (onWord/offWord). Returns false — and leaves
// `out` untouched — for anything else, so a mistyped value is rejected loudly
// instead of being applied as the safe-side-but-wrong "off" (defect D5).
static bool parseBoolish(JsonVariantConst v, const char* onWord, const char* offWord, bool& out) {
    if (v.is<bool>()) {
        out = v.as<bool>();
        return true;
    }
    if (!v.is<const char*>()) return false;
    String s = v.as<const char*>();
    s.trim();
    s.toLowerCase();
    if (s == onWord) { out = true; return true; }
    if (s == offWord) { out = false; return true; }
    return false;
}

// ---------------------------------------------------------------------------
// switch slot
// ---------------------------------------------------------------------------
static void applySwitchRelays() {
    relaySet(RELAY_PA_REMOTE, switchState.pa);
    relaySet(RELAY_TRX_REMOTE, switchState.trx);
    // read back
    switchState.pa = relayGet(RELAY_PA_REMOTE);
    switchState.trx = relayGet(RELAY_TRX_REMOTE);
}

static void handleSwitchCmd(const char* topic, const uint8_t* payload, unsigned int len) {
    JsonDocument doc;
    if (deserializeJson(doc, payload, len)) return;
    String action = doc["action"] | "";
    bool on;
    if (action == "set_pa") {
        if (!parseBoolish(doc["value"], "on", "off", on)) return;  // bad value — drop, relay unchanged
        if (paBootOffPending) {
            if (on && millis() - paBootOffMs < PA_BOOT_OFF_GUARD_MS) return;  // pre-reboot retained "on"
            paBootOffPending = false;  // our boot "off" echo (or any off) ends the guard
        }
        switchState.pa = on;
        applySwitchRelays();
    } else if (action == "set_trx") {
        if (!parseBoolish(doc["value"], "on", "off", on)) return;
        switchState.trx = on;
        applySwitchRelays();
    } else {
        return;  // unknown action — drop
    }
    // Publish the readback state for this slot immediately after a command.
    if (gSwitch && gSwitch->connected()) publishSwitchState(*gSwitch);
}

// ---------------------------------------------------------------------------
// /meta + /state publishers
// ---------------------------------------------------------------------------
static void publishSwitchMeta(SlotMqtt& s) {
    JsonDocument doc;
    doc["schema"] = "1.0";
    doc["role"] = "switch";
    JsonObject dev = doc["device"].to<JsonObject>();
    dev["model"] = DEVICE_MODEL;
    dev["serial"] = DEVICE_SERIAL;
    dev["firmware"] = FW_VERSION;
    doc["link"] = "wifi";
    doc["host"] = "embedded";
    JsonObject caps = doc["capabilities"].to<JsonObject>();
    JsonArray chans = caps["channels"].to<JsonArray>();
    chans.add("pa"); chans.add("trx");
    caps["exclusive"] = false;
    JsonObject kind = caps["kind"].to<JsonObject>();
    kind["pa"] = "remote_on";
    kind["trx"] = "remote_on";
    JsonObject rmap = caps["relay_map"].to<JsonObject>();
    rmap["pa"] = 3;
    rmap["trx"] = 4;
    JsonObject expose = doc["expose"].to<JsonObject>();
    JsonObject edev = expose["device"].to<JsonObject>();
    edev["name"] = DEVICE_MODEL;
    edev["model"] = DEVICE_MODEL;
    edev["manufacturer"] = "M5Stack";
    JsonArray fields = expose["fields"].to<JsonArray>();
    auto addField = [&](const char* key, const char* name) {
        JsonObject f = fields.add<JsonObject>();
        f["key"] = key;
        f["name"] = name;
        f["type"] = "enum";
        JsonArray opts = f["options"].to<JsonArray>();
        opts.add("on"); opts.add("off");
        f["writable"] = true;
        JsonObject cmd = f["command"].to<JsonObject>();
        cmd["action"] = String("set_") + key;
        cmd["value_key"] = "value";
        cmd["value_type"] = "string";
    };
    addField("pa", "PA remote-on");
    addField("trx", "TRX remote-on");
    String out;
    serializeJson(doc, out);
    s.publish("meta", true, out.c_str());
}

static void publishSwitchState(SlotMqtt& s) {
    JsonDocument doc;
    doc["ts"] = millis();  // uptime ms (no RTC; monotonic freshness marker)
    doc["pa"] = switchState.pa ? "on" : "off";
    doc["trx"] = switchState.trx ? "on" : "off";
    doc["device_online"] = true;  // the PLC is up if it's publishing
    String out;
    serializeJson(doc, out);
    s.publish("state", true, out.c_str());
}

static void publishSwitchCmd(const char* action, const char* value) {
    if (!gSwitch || !gSwitch->connected()) return;
    JsonDocument doc;
    doc["action"] = action;
    doc["value"] = value;
    String out;
    serializeJson(doc, out);
    gSwitch->publish("cmd", true, out.c_str());
}

// ---------------------------------------------------------------------------
// local LCD UI — one column per front-panel button (drawing lives in ui.h)
// ---------------------------------------------------------------------------
// The M5 Stamp PLC has a 240x135 LCD and three buttons below it: A (left),
// B (middle), C (right). The screen has one column over each button:
// A = unused (blank), B = PA power, C = TRX power.

// The LCD is mounted landscape on the PLC front panel. Rotation 1 gives a
// normal, left-to-right landscape orientation.
constexpr uint8_t UI_ROTATION = 1;

static void uiInit() {
    M5StamPLC.setBacklight(true);
    auto& d = M5StamPLC.Display;
    d.setRotation(UI_ROTATION);
    d.fillScreen(0x000000);
}

// uiModel snapshots what the screen shows from live state.
static ui::Model uiModel() {
    ui::Model m;
    m.paOn = relayGet(RELAY_PA_REMOTE);
    m.trxOn = relayGet(RELAY_TRX_REMOTE);

    const bool wifiUp = (WiFi.status() == WL_CONNECTED);
    m.link = !wifiUp ? ui::LINK_NONE : (gSwitch && gSwitch->connected() ? ui::LINK_MQTT : ui::LINK_WIFI);
    return m;
}

static void uiRender() {
    static unsigned long lastUiRender = 0;
    static unsigned long lastReassert = 0;
    static unsigned long lastFullRepaint = 0;
    static ui::Painter painter;
    if (millis() - lastUiRender < UI_REFRESH_MS) return;
    lastUiRender = millis();
    auto& d = M5StamPLC.Display;
    // setRotation always re-sends COLMOD + MADCTL to the controller (M5GFX
    // Panel_LCD::update_madctl), so a panel that lost its orientation recovers.
    if (millis() - lastReassert >= UI_PANEL_REASSERT_MS) {
        lastReassert = millis();
        d.setRotation(UI_ROTATION);
    }
    if (millis() - lastFullRepaint >= UI_FULL_REPAINT_MS) {
        lastFullRepaint = millis();
        painter.painted = false;  // next paint clears and redraws everything
    }
    ui::paint(d, uiModel(), painter);
}

static void handleButtons() {
    static unsigned long lastBtnMs = 0;
    if (millis() - lastBtnMs < UI_BTN_DEBOUNCE_MS) return;

    // BtnA (leftmost) is unused.

    // BtnB (middle) toggles PA remote power.
    if (M5StamPLC.BtnB.wasPressed()) {
        lastBtnMs = millis();
        switchState.pa = !switchState.pa;
        applySwitchRelays();
        publishSwitchCmd("set_pa", switchState.pa ? "on" : "off");
        if (gSwitch && gSwitch->connected()) publishSwitchState(*gSwitch);
    }
    // BtnC (rightmost) toggles TRX remote power.
    if (M5StamPLC.BtnC.wasPressed()) {
        lastBtnMs = millis();
        switchState.trx = !switchState.trx;
        applySwitchRelays();
        publishSwitchCmd("set_trx", switchState.trx ? "on" : "off");
        if (gSwitch && gSwitch->connected()) publishSwitchState(*gSwitch);
    }
}

// ---------------------------------------------------------------------------
// slot instance + connect bookkeeping
// ---------------------------------------------------------------------------
SlotMqtt* gSwitch = nullptr;

// Connect hooks run inside SlotMqtt::onConnect (same call as the dial), after
// /status online + /cmd subscribe — the R8.1 reconnect order.
static bool onSwitchConnected() {
    static bool firstConnect = true;
    if (firstConnect) {
        firstConnect = false;
        paBootOffMs = millis();
        publishSwitchCmd("set_pa", "off");  // boot default: PA power off (see paBootOffPending)
    }
    publishSwitchMeta(*gSwitch);
    publishSwitchState(*gSwitch);
    return true;
}

// ---------------------------------------------------------------------------
// WiFi
// ---------------------------------------------------------------------------
static void wifiConnect() {
    WiFi.mode(WIFI_STA);
    WiFi.setSleep(false);  // reliability over power on a mains-powered PLC
    WiFi.begin(WIFI_SSID, WIFI_PASSWORD);
    // Non-blocking: loop() waits for WiFiClass to connect.
}

// ---------------------------------------------------------------------------
// ArduinoOTA (network firmware updates)
// ---------------------------------------------------------------------------
static void otaInit() {
    ArduinoOTA.setHostname(DEVICE_SERIAL);
    ArduinoOTA.setPassword(OTA_PASSWORD);
    ArduinoOTA.onError([](ota_error_t err) {
        // Errors are logged only; the main loop keeps running.
        (void)err;
    });
    ArduinoOTA.begin();
}

// ---------------------------------------------------------------------------
// setup / loop
// ---------------------------------------------------------------------------
SlotMqtt switchSlot(SWITCH_BASE, "switch", handleSwitchCmd, onSwitchConnected, MQTT_BUFFER_SIZE);

void setup() {
    relayInit();
    uiInit();
    wifiConnect();
    otaInit();
    gSwitch = &switchSlot;
    // Publish meta/states are driven from loop()'s connect-edge handler.
}

void loop() {
    // 1. Update M5Unified internals (button debouncing etc.). Do this every
    //    iteration so the front-panel buttons work even when WiFi/MQTT are down.
    M5StamPLC.update();

    // 2. Front-panel button toggles: B = PA remote-on, C = TRX remote-on.
    handleButtons();

    // 3. WiFi + MQTT.
    static unsigned long lastWifiCheck = 0;
    static bool linkLost = false;
    bool wifiUp = (WiFi.status() == WL_CONNECTED);
    if (wifiUp) {
        if (linkLost) {
            // Force a fresh session so the connect hook re-subscribes /cmd and
            // re-publishes meta/state.
            switchSlot.drop();
            linkLost = false;
        }
        switchSlot.loop();
        ArduinoOTA.handle();
    } else {
        linkLost = true;
        if (millis() - lastWifiCheck > 5000) {
            lastWifiCheck = millis();
            WiFi.reconnect();
        }
    }

    // 4. Local LCD (repaints only what changed).
    uiRender();

    delay(LOOP_DELAY_MS);  // ~20 Hz poll; keeps CPU cool vs. a tight 10 ms loop
}