package decodes

import "testing"

func TestParse(t *testing.T) {
	cases := []struct{ msg, sender, grid string }{
		{"CQ G4DBW JO01", "G4DBW", "JO01"},
		{"CQ SP8WB KO00", "SP8WB", "KO00"},
		{"CQ DL1ABC", "DL1ABC", ""},
		{"CQ DX K1ABC FN42", "K1ABC", "FN42"},
		{"CQ POTA W1AW/7 DN31", "W1AW/7", "DN31"},
		{"CQ 290 K1ABC FN42", "K1ABC", "FN42"},
		{"CQ PA/DL9ET JO21", "PA/DL9ET", "JO21"},
		{"M0LMN DL1IP RR73", "DL1IP", ""},
		{"SP7ENZ OE6PVG JN77", "OE6PVG", "JN77"},
		{"DL9ET/P PD3JW JO21", "PD3JW", "JO21"},
		{"K1ABC G4XYZ -12", "G4XYZ", ""},
		{"K1ABC G4XYZ R+05", "G4XYZ", ""},
		{"K1ABC G4XYZ RRR", "G4XYZ", ""},
		{"K1ABC G4XYZ 73", "G4XYZ", ""},
		{"K1ABC W9XYZ R EN37", "W9XYZ", "EN37"},
		{"K1ABC W9XYZ R RR73", "", ""},
		{"K1ABC W9XYZ X EN37", "", ""},
		{"DM9YL HA9FMR", "HA9FMR", ""},
		{"<...> HA7TM JN97", "HA7TM", "JN97"},
		{"<G5MAI/QRP> DL2JPN", "DL2JPN", ""},
		{"<MW3FLI> G5MAI/QRP", "G5MAI/QRP", ""},
		{"3DA0XYZ E51ABC -10", "E51ABC", ""},
		// no sender
		{"DL1ABC <G4XYZ> -12", "", ""},              // hashed sender
		{"CQ <G4XYZ>", "", ""},                      // hashed CQ
		{"6K2MAS RR73; RA0SE <EI4KKB> -08", "", ""}, // Fox/Hound
		{"<...> <...> R 521414 CP77JK", "", ""},     // contest exchange of hashed calls
		{"TNX FOR QSO", "", ""},                     // free text
		{"PSE QSY 7074", "", ""},                    // free text
		{"0123456789ABCDEF01", "", ""},              // telemetry
		{"K1ABC G4XYZ HELLO", "", ""},               // not a standard third word
		{"CQ RR73", "", ""},                         // not a call
		{"", "", ""},
	}
	for _, c := range cases {
		s, g := Parse(c.msg)
		if s != c.sender || g != c.grid {
			t.Errorf("Parse(%q) = %q, %q; want %q, %q", c.msg, s, g, c.sender, c.grid)
		}
	}
}

func TestIsGridIsCall(t *testing.T) {
	for _, g := range []string{"JO01", "AA00", "RR99"} {
		if !IsGrid(g) {
			t.Errorf("IsGrid(%q) false", g)
		}
	}
	for _, g := range []string{"RR73", "SA00", "JO1", "JO012"} {
		if IsGrid(g) {
			t.Errorf("IsGrid(%q) true", g)
		}
	}
	for _, c := range []string{"JO01", "RR73", "CQ", "-12", "DX", "73", "R+05"} {
		if IsCall(c) {
			t.Errorf("IsCall(%q) true", c)
		}
	}
}
