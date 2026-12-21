package ha

import (
	"hadiscovery/internal/expose"
)

// Diagnostic renders a single diagnostic binary_sensor for a slot that publishes /meta
// without an `expose` block, so the slot is at least visible in HA as a device with a
// liveness entity. The entity reads the slot's own /status plane (plain "online"/"offline"
// string) and is tagged entity_category "diagnostic". It reads "off" when the slot
// publishes "offline", not "unavailable". Generic — not per-role. area is the
// deployment-wide `suggested_area` fallback (see Render).
func Diagnostic(prefix, area string, m expose.SlotMeta) Entity {
	nodeID := NodeID(m)
	const oid = "online"
	p := discoveryPayload{
		UniqueID:       nodeID + "_" + oid,
		Name:           m.Role,
		StateTopic:     m.Addr + "/status",
		PayloadOn:      "online",
		PayloadOff:     "offline",
		EntityCategory: "diagnostic",
		// No availability block: the entity's state IS the /status plane. An
		// availability entry on the same topic would turn "offline" into
		// "unavailable" instead of "off", so an HA automation on `to: 'off'` would
		// never fire (same reason render.go gates the device_online entity on the
		// bridge layer only).
		Device: deviceBlock(m, nodeID, area),
		Origin: originPayload{Name: "hadiscovery", SWVersion: Version},
	}
	return Entity{
		Component: "binary_sensor",
		ObjectID:  oid,
		Topic:     ConfigTopic(prefix, "binary_sensor", nodeID, oid),
		Payload:   marshal(p),
	}
}
