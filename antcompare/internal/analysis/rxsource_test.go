package analysis

import (
	"strings"
	"testing"
	"time"
)

// Decode observations have no report time stamp: they stay out of the offset
// histogram. The RX source of pooled runs is merged.
func TestDecodesSourceAndOffsets(t *testing.T) {
	r1 := simRun(simCfg{seed: 1, nSta: 5, nBlocks: 4, pObs: 1, swapAt: -1})
	r1.RXSource, r1.RXDecodes = RXDecodes, 3
	for i := 0; i < 3; i++ {
		b := r1.Blocks[i]
		r1.Obs = append(r1.Obs, Obs{Dir: DirRX, Counterpart: "K1ABC", Side: b.Side, Block: i, Slot: b.Start.Add(15 * time.Second),
			SNR: -10, Source: SourceDecode})
	}
	res := Analyze([]Run{r1}, fast())
	if len(res.OffsetHist[DirRX]) != 0 || res.OffsetHist[DirTX][1] == 0 {
		t.Errorf("offsets %+v", res.OffsetHist)
	}
	if res.RXSource != RXDecodes || res.RXDecodes != 3 || res.RX.Reports[SideA] != 2 {
		t.Errorf("rx source %q %d reports %+v", res.RXSource, res.RXDecodes, res.RX.Reports)
	}
	// Blocks A0, B1, A2: each block pairs once, so one pair.
	if len(res.RX.Pairs) != 1 {
		t.Errorf("rx pairs %d, want 1", len(res.RX.Pairs))
	}
	r2 := simRun(simCfg{seed: 2, nSta: 5, nBlocks: 4, pObs: 1, swapAt: -1})
	r2.RXSource = RXPSK
	if got := Analyze([]Run{r1, r2}, fast()).RXSource; got != RXMixed {
		t.Errorf("pooled source %q", got)
	}
	if !strings.Contains(RXSourceText(RXDecodes, 7), "(7 decodes in RX slots)") || RXSourceText("", 0) != "" ||
		!strings.Contains(RXSourceText(RXPSK, 0), "PSK Reporter") {
		t.Error("RXSourceText")
	}
}
