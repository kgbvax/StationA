package bridge

import (
	"encoding/json"
	"fmt"

	"acom1200s-pa-bridge/internal/ha"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
)

// publishDiscovery serializes a ha.DiscoveryConfig to JSON and publishes it
// to the config topic (always retained, so HA picks it up on its restart).
func publishDiscovery(pub sharedmqtt.Publisher, topic string, cfg ha.DiscoveryConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal discovery: %w", err)
	}
	return pub.Publish(topic, true, b)
}
