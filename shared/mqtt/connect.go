package mqtt

import (
	"log/slog"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// Options returns paho client options with the slot connection lifecycle:
// broker and client ID, auto-reconnect, connect retry every retry, a retained
// "offline" will (QoS 1) on statusTopic, and a Warn log line on a lost
// connection. It holds no credentials: the caller sets them from its own
// configuration (runtime-library.md). The caller also sets OnConnect and any
// other option it needs, and may replace OnConnectionLost.
func Options(broker, clientID, statusTopic string, retry time.Duration, log *slog.Logger) *pahomqtt.ClientOptions {
	opts := pahomqtt.NewClientOptions()
	opts.AddBroker(broker)
	opts.SetClientID(clientID)
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(retry)
	opts.SetWill(statusTopic, "offline", 1, true)
	opts.OnConnectionLost = func(_ pahomqtt.Client, err error) {
		log.Warn("MQTT connection lost", "err", err)
	}
	return opts
}

// PublishOnline publishes the retained "online" status (QoS 1). It does not
// wait on the token, so it is safe on paho's OnConnect goroutine.
func PublishOnline(c pahomqtt.Client, statusTopic string) {
	c.Publish(statusTopic, 1, true, []byte("online"))
}

// Subscribe subscribes topic with h and waits at most timeout, so a stalled
// SUBACK cannot park paho's OnConnect goroutine and skip the later
// subscriptions (review S1f). A failure is logged at Warn and reported as false.
func Subscribe(c pahomqtt.Client, topic string, qos byte, h pahomqtt.MessageHandler, timeout time.Duration, log *slog.Logger) bool {
	tok := c.Subscribe(topic, qos, h)
	if !tok.WaitTimeout(timeout) || tok.Error() != nil {
		log.Warn("subscribe failed", "topic", topic, "err", tok.Error())
		return false
	}
	return true
}

// CmdHandler wraps dispatch as a one-shot /cmd subscription callback. /cmd is
// intent, not state: a retained delivery is a stale command that the broker
// replays on every (re)subscribe (for example a Home Assistant write, which
// hadiscovery publishes retained), so acting on it would re-fire the command
// on every restart or reconnect (model §8 rule 1). Retained deliveries are
// dropped, with a Warn when they carry a payload. An empty payload is the
// clear-retained echo, not a command, and is ignored silently.
//
// dispatch runs on paho's goroutine and must not block; hand the payload to a
// jobs worker (Enqueue). The payload slice is only valid during the call.
func CmdHandler(log *slog.Logger, dispatch func([]byte)) pahomqtt.MessageHandler {
	return func(_ pahomqtt.Client, m pahomqtt.Message) {
		if m.Retained() {
			if len(m.Payload()) > 0 {
				log.Warn("ignoring retained /cmd (stale intent; /cmd is one-shot)", "topic", m.Topic())
			}
			return
		}
		if len(m.Payload()) == 0 {
			return
		}
		dispatch(m.Payload())
	}
}
