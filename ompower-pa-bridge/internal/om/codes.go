package om

import "fmt"

// codeTexts are the meanings of the FA (fault) and WG (warning) codes. Both
// use the same numbers (see docs/ompower-device-protocol.md, "Fault and
// warning codes").
var codeTexts = map[int]string{
	1:  "output power is too high",
	2:  "reflected power is too high",
	3:  "input power is too high",
	4:  "plate current is too high",
	5:  "plate voltage is low",
	6:  "screen current is too high",
	7:  "screen voltage is low",
	8:  "grid current is too high",
	9:  "grid voltage is low",
	10: "heating voltage is out of limits",
	11: "SWR is too high",
	12: "gain is low",
	13: "PA temperature is high",
	14: "mains voltage is low",
	15: "blower is not rotating",
}

// codeText renders a code as cleartext with the raw code behind it, for
// example "screen current is too high (FA6)". kind ("fault", "warning") is
// only used for a code without a known meaning.
func codeText(kind, prefix string, code int) string {
	if t, ok := codeTexts[code]; ok {
		return fmt.Sprintf("%s (%s%d)", t, prefix, code)
	}
	return fmt.Sprintf("%s %s%d", kind, prefix, code)
}
