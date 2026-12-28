package bridge

// metaPayload is the retained /meta birth certificate (integration model §3,
// §7.1). Same shape as acom1200s-pa-bridge.
type metaPayload struct {
	Schema       string           `json:"schema"`
	Role         string           `json:"role"`
	Device       metaDevice       `json:"device"`
	Link         string           `json:"link,omitempty"`
	Location     string           `json:"location,omitempty"`
	Host         string           `json:"host,omitempty"`
	Capabilities metaCapabilities `json:"capabilities"`
	Expose       metaExpose       `json:"expose"`
}

type metaDevice struct {
	Model    string `json:"model"`
	Serial   string `json:"serial"`
	Firmware string `json:"firmware,omitempty"`
}

type metaCapabilities struct {
	Bands      []string `json:"bands"`
	MaxPowerW  int      `json:"max_power_w"`
	BandSource string   `json:"band_source"`
	RfSample   bool     `json:"rf_sample"`
	KeyInput   string   `json:"key_input"`
	AlcOut     bool     `json:"alc_out"`
	Modes      []string `json:"modes"`
}

type metaExpose struct {
	Device metaExposeDevice  `json:"device"`
	Fields []metaExposeField `json:"fields"`
}

type metaExposeDevice struct {
	Name         string `json:"name,omitempty"`
	Model        string `json:"model,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

type metaExposeField struct {
	Key        string       `json:"key"`
	Name       string       `json:"name"`
	Type       string       `json:"type"`
	Unit       string       `json:"unit,omitempty"`
	Class      string       `json:"class,omitempty"`
	StateClass string       `json:"state_class,omitempty"`
	Options    []string     `json:"options,omitempty"`
	OptionsRef string       `json:"options_ref,omitempty"`
	Writable   bool         `json:"writable,omitempty"`
	Command    *metaCommand `json:"command,omitempty"`
}

type metaCommand struct {
	Action    string `json:"action"`
	ValueKey  string `json:"value_key"`
	ValueType string `json:"value_type"`
}

func (b *Bridge) meta(id identity) metaPayload {
	mode := metaExposeField{Key: "mode", Name: "Mode", Type: "enum", OptionsRef: "modes"}
	if b.cfg.ModeWritable {
		mode.Writable = true
		mode.Command = &metaCommand{Action: "set_mode", ValueKey: "value", ValueType: "string"}
	}
	power := metaExposeField{Key: "power", Name: "Power", Type: "enum", Options: []string{"on", "off"}}
	if b.cfg.PowerWritable {
		power.Writable = true
		power.Command = &metaCommand{Action: "set_power", ValueKey: "value", ValueType: "string"}
	}
	return metaPayload{
		Schema:   "1.0",
		Role:     "pa",
		Device:   metaDevice{Model: id.model, Serial: id.serial, Firmware: id.firmware},
		Link:     b.cfg.DeviceLink,
		Location: b.cfg.Location,
		Host:     b.cfg.Host,
		Capabilities: metaCapabilities{
			Bands:     b.cfg.Bands,
			MaxPowerW: b.cfg.MaxPowerW,
			// The amplifier reads the transceiver's CAT on its TCVR port and
			// switches band from it; the bridge reports the band, never sets it.
			BandSource: "cat",
			RfSample:   true, // the amplifier measures and reports forward/reflected power
			KeyInput:   "hardware",
			AlcOut:     true,
			Modes:      []string{"operate", "standby"},
		},
		Expose: metaExpose{
			Device: metaExposeDevice{Name: id.model, Model: id.model, Manufacturer: "OM Power"},
			Fields: []metaExposeField{
				mode,
				{Key: "band", Name: "Band", Type: "enum", OptionsRef: "bands"},
				power,
				{Key: "keyed", Name: "Keyed", Type: "enum", Options: []string{"rx", "tx", "inhibited"}},
				{Key: "fwd_power_w", Name: "Forward Power", Type: "number", Unit: "W", Class: "power", StateClass: "measurement"},
				{Key: "rfl_power_w", Name: "Reflected Power", Type: "number", Unit: "W", Class: "power", StateClass: "measurement"},
				{Key: "temp_c", Name: "Temperature", Type: "number", Unit: "°C", Class: "temperature", StateClass: "measurement"},
				{Key: "swr", Name: "SWR", Type: "number", StateClass: "measurement"},
				{Key: "fault", Name: "Fault", Type: "enum", Options: []string{"none", "swr", "temp", "reflected", "other"}},
				{Key: "pa_state", Name: "PA State", Type: "string"},
				{Key: "device_online", Name: "Device Online", Type: "boolean"},
			},
		},
	}
}
