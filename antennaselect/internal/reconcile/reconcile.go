// Package reconcile implements the antenna-selection decision logic: the priority ladder
// (integration model §5), cold-switch sequencing (§6), and the controller-map band-follow
// binding (§4, §7.1). It is deliberately free of MQTT and I/O so it can be unit-tested in
// full; the mqtt package feeds it Inputs and acts on the Actions it returns.
package reconcile

import (
	"sort"

	"antennaselect/internal/config"
)

// TX states as seen on radio/state.
const (
	TXReceive  = "rx"
	TXTransmit = "tx"
)

// Ladder sources (integration model §5), published on antenna-select/state.source.
const (
	// SourceLock is the antenna-mode lock (hf/ant-mode storm/maintenance): the
	// highest tier, above the manual stand-down.
	SourceLock     = "lock"
	SourceIdle     = "idle"
	SourceOperator = "operator"
	SourceAuto     = "auto"
)

// Derived operating modes.
const (
	ModeAuto   = "auto"
	ModeManual = "manual"
)

const (
	// RequestAuto is the operator-request value that releases a hold. Exported
	// for the mqtt layer, which must recognize a release to leave the idle
	// clock untouched (a hold marks presence; a release does not).
	RequestAuto = "auto"
	// RequestManual is the operator manual stand-down: the operator owns the
	// switch and drives it directly, and the reconciler must never move the
	// antenna automatically — no band-policy select, no follow bindings, and
	// no idle walk-away grounding (which is itself an automatic move). It is
	// a hard station requirement, not a convenience.
	RequestManual = "manual"
	// PortOff is the switch's no-radiate / grounded position.
	PortOff = "off"
)

// Inputs is the latest known state the reconciler resolves over. Zero values mean
// "unknown"; RadioOnline gates whether radio-derived fields may be trusted (§10). It is
// the AND of bridge liveness (radio/status LWT) and radio-link liveness
// (radio/state.device_online) — see the mqtt layer, which computes it.
type Inputs struct {
	RadioOnline     bool
	RadioBand       string // canonical band name, e.g. "20m"
	RadioFreqHz     int64
	RadioTX         string // TXReceive | TXTransmit | "" (unknown)
	StationActivity string // "active" | "inactive" | "" (unknown -> treated as active)
	OperatorRequest string // "" | requestAuto | "off" | any switch port (e.g. "port1", "port3", "port6")
	SwitchSelected  string // "off" | any switch port | "" (unknown)
	SwitchSettled   bool

	// Locked is the hf/ant-mode lock (storm/maintenance, shared/antmode
	// State.Locked): the lock tier stands every automatic binding down except
	// the PA band-follow. LockGround is lock.ground: hold the switch at off.
	// The lock is not activity — it never touches StationActivity.
	Locked     bool
	LockGround bool

	// BandChoice is the operator's antenna choice per band (band -> port), for
	// bands with band_policy.alternates. The auto tier uses it only when the port
	// is one of Options(band); anything else falls back to the band's default.
	BandChoice map[string]string
}

// Decision is the resolved intent: which port the reconciler wants and why.
type Decision struct {
	Mode   string // ModeAuto | ModeManual (derived: manual iff an operator hold is active)
	Target string // "off" | any switch port; empty when unresolvable (hold last)
	Source string // SourceLock | SourceIdle | SourceOperator | SourceAuto
}

// Actions is what the reconciler wants the MQTT layer to emit after an input change.
type Actions struct {
	Decision Decision

	// SelectPort is non-empty when a switch select should be emitted now. It is withheld
	// (empty) when the target already matches, is unresolvable, or a port change is being
	// deferred because the radio is transmitting (see DeferredForTX).
	SelectPort string

	// DeferredForTX is true when a needed port change is being held back because the radio
	// is in TX (cold-switch discipline, §6). The MQTT layer should log it and re-resolve
	// when the radio returns to RX.
	DeferredForTX bool

	// FollowFreqHz is non-zero when the band-follow binding should push this frequency
	// to the configured controller slot (only while the followed antenna is selected).
	FollowFreqHz int64

	// SetBand is non-empty when the PA band-follow binding should push this band label to
	// the configured PA slot's /cmd (model §7.1 soft binding pa.set_band ← radio.band).
	// The PA is always in the RF path, so (unlike FollowFreqHz) this is NOT gated on
	// antenna selection — only on radio online + a known band. No TX gate: PA hot-switch
	// protection is hardware (model/ACOM design).
	SetBand string

	// SetInline is non-nil when the tuner-follow binding should push an in-line/bypass
	// intent to the configured tuner slot's /cmd (model §7.1 soft binding
	// tuner.set_inline ← band_policy, §10 residual). nil = no emit; non-nil = emit that
	// bool (true = ATU in line, false = bypass). Engages the ATU when the selected
	// resource is one of the tuner's resources AND the band is non-resonant; bypasses otherwise.
	// Gated on radio online + a known band (§10), like SetBand, and withheld while the
	// radio transmits (nil until RX).
	SetInline *bool
}

// Reconciler holds config and the followed resource's port resolved from the wiring map.
// It is stateless with respect to inputs — every decision is a pure function of
// (config, Inputs) — which keeps it trivially testable.
type Reconciler struct {
	cfg             config.Config
	resourceToPort  map[string]string
	policyResources []string            // band_policy resource names in stable sorted order
	followPort      string              // port of band_follow.resource; empty = band-follow disabled
	tunerPorts      []string            // ports of the tuner_follow resources; empty = tuner-follow disabled
	tunerBands      map[string][]string // port -> bands on which the ATU goes in line there
}

// New builds a Reconciler from validated config.
func New(cfg config.Config) *Reconciler {
	r2p := cfg.ResourceToPort()
	resources := make([]string, 0, len(cfg.BandPolicy.Bands))
	for r := range cfg.BandPolicy.Bands {
		resources = append(resources, r)
	}
	sort.Strings(resources)
	var tunerPorts []string
	tunerBands := map[string][]string{}
	for _, res := range cfg.TunerFollow.AllResources() {
		if port := r2p[res]; port != "" {
			tunerPorts = append(tunerPorts, port)
			tunerBands[port] = cfg.TunerFollow.BandsFor(res)
		}
	}
	return &Reconciler{
		cfg:             cfg,
		resourceToPort:  r2p,
		policyResources: resources,
		followPort:      r2p[cfg.BandFollow.Resource],
		tunerPorts:      tunerPorts,
		tunerBands:      tunerBands,
	}
}

// holdActive reports whether an operator hold is in effect. An empty request or the
// explicit "auto" release both mean no hold.
func holdActive(request string) bool {
	return request != "" && request != RequestAuto
}

// Resolve applies the priority ladder. The returned bool is false when the auto tier
// cannot resolve a target (radio offline or band unknown and no higher tier asserting),
// in which case Target is empty and the caller should hold the last selection.
func (r *Reconciler) Resolve(in Inputs) Decision {
	mode := ModeAuto
	if holdActive(in.OperatorRequest) {
		mode = ModeManual
	}

	// Lock tier — the antenna-mode lock (hf/ant-mode storm/maintenance). It
	// outranks the manual stand-down (station decision, docs/known-issues.md
	// "HF antenna mode"): a storm grounds the antenna even when the operator
	// owns the switch. antmode builds the lock up in safe order — ground first
	// — so a lock without ground yet resolves nothing (hold the last
	// selection) but still owns the source: no tier below it may move the
	// switch or follow the radio until the lock grounds or ends.
	if in.Locked {
		if in.LockGround {
			return Decision{Mode: mode, Target: PortOff, Source: SourceLock}
		}
		return Decision{Mode: mode, Target: "", Source: SourceLock}
	}

	// Tier 0 — operator manual stand-down. The operator owns the switch and the
	// reconciler resolves nothing: no target, no move, ever. This deliberately
	// outranks the idle tier — walk-away grounding is itself an automatic move,
	// and the manual requirement ("the antenna is never moved automatically
	// while in manual") has no exception for it. An operator who wants the
	// station grounded while in manual requests "off" explicitly.
	if in.OperatorRequest == RequestManual {
		return Decision{Mode: mode, Target: "", Source: SourceOperator}
	}

	// Tier 1 — idle. Station inactive forces off and overrides everything, including an
	// operator hold (walk-away safety, §10). Unknown activity is treated as active.
	if in.StationActivity == "inactive" {
		return Decision{Mode: mode, Target: PortOff, Source: SourceIdle}
	}

	// Tier 2 — operator hold.
	if holdActive(in.OperatorRequest) {
		return Decision{Mode: mode, Target: in.OperatorRequest, Source: SourceOperator}
	}

	// Tier 3 — auto: band policy. Never trust radio state unless the radio is online (§10).
	// An empty or "unknown" band is a transient "no slice/frequency yet" state from
	// flexbridge (reconnect Reset, a panadapter re-created with center 0 Hz), not a
	// tuning intent: resolving it to the fallback chattered the antenna to the fallback
	// resource and back on every reconnect (seen live 2026-10-10). Hold the last
	// selection instead — only a known-but-unmatched band (160m, gen, …) reaches the
	// fallback via portForBand.
	if in.RadioOnline && knownBand(in.RadioBand) {
		if port, ok := r.ChosenPort(in.RadioBand, in.BandChoice); ok {
			return Decision{Mode: mode, Target: port, Source: SourceAuto}
		}
	}
	// Unresolvable: keep the last selection (empty target = no change).
	return Decision{Mode: mode, Target: "", Source: SourceAuto}
}

// Options lists the ports the operator may choose between on band: the band's default
// port first, then its band_policy.alternates in config order (duplicates and unwired
// resources dropped). Nil when the band has no alternates — there is no choice.
func (r *Reconciler) Options(band string) []string {
	alts := r.cfg.BandPolicy.Alternates[band]
	if !knownBand(band) || len(alts) == 0 {
		return nil
	}
	def, ok := r.portForBand(band)
	if !ok {
		return nil
	}
	out := []string{def}
	for _, resource := range alts {
		if port, ok := r.resourceToPort[resource]; ok && !contains(out, port) {
			out = append(out, port)
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// ChosenPort is the auto-tier port for band: the operator's choice when it is one of
// Options(band), else the band's default (portForBand).
func (r *Reconciler) ChosenPort(band string, choice map[string]string) (string, bool) {
	if p, ok := choice[band]; ok && contains(r.Options(band), p) {
		return p, true
	}
	return r.portForBand(band)
}

// portForBand maps a band name to a port via the band policy and wiring map. Unmatched
// bands (including 160m and the out-of-band "gen" marker) use the configured fallback
// resource. Returns ok=false only if even the fallback cannot be resolved (which
// Validate() rules out at load time).
//
// An empty band never reaches here from Resolve, which holds the last selection for that
// transient state instead of falling through to the fallback; the `band != ""` guard below
// is defense-in-depth should portForBand be called from elsewhere.
//
// The scan uses policyResources (sorted at construction) instead of ranging over the
// band_policy map so the same config always resolves to the same port, even if a band
// is listed under multiple resources. Validate() rejects overlapping bands that map to
// different ports; harmless aliases mapping to the same port resolve deterministically.
func (r *Reconciler) portForBand(band string) (string, bool) {
	if band != "" {
		for _, resource := range r.policyResources {
			for _, b := range r.cfg.BandPolicy.Bands[resource] {
				if b == band {
					if port, ok := r.resourceToPort[resource]; ok {
						return port, true
					}
				}
			}
		}
	}
	if port, ok := r.resourceToPort[r.cfg.BandPolicy.Fallback]; ok {
		return port, true
	}
	return "", false
}

// Next resolves the decision and determines the concrete actions to emit, applying
// cold-switch sequencing and the band-follow binding.
func (r *Reconciler) Next(in Inputs) Actions {
	d := r.Resolve(in)
	act := Actions{Decision: d}

	// Cold-switch sequencing (§6): only move the port when the target is known and differs
	// from what the switch actually reports, and never while transmitting.
	if d.Target != "" && d.Target != in.SwitchSelected {
		if in.RadioTX == TXTransmit {
			act.DeferredForTX = true
		} else {
			act.SelectPort = d.Target
		}
	}

	// Manual stand-down: the operator owns the switch, so no follow binding fires
	// either — band-follow, PA band-follow, and tuner in-line all stand down with
	// the selection itself. The reconciler's only publication in manual is its own
	// /state (mode=manual, target empty, source=operator) — plus, under the
	// antenna-mode lock, the grounding select above (the lock outranks manual;
	// in manual without a lock Target is empty, so act carries no select).
	if in.OperatorRequest == RequestManual {
		return act
	}

	// Band-follow (§4 controller map, §7.1): drive the followed antenna's controller to
	// the radio frequency while that antenna is the selected one. Gate on the resolved
	// target so we don't tune a beam that is not in circuit. Never under the
	// antenna-mode lock: ultrabridge refuses frequency while locked and keeps the
	// elements retracted; the mqtt layer resets the follow dedup on unlock so the
	// unchanged frequency is re-sent and re-extends them.
	if !in.Locked && r.followPort != "" && d.Target == r.followPort && in.RadioOnline && in.RadioFreqHz > 0 {
		act.FollowFreqHz = in.RadioFreqHz
	}

	// PA band-follow (§7.1 soft binding pa.set_band ← radio.band): pre-position the amp to
	// the radio's band so the ACOM (which auto-bands by RF sense) doesn't trip on the 1st
	// TX on a new band. The PA is always in the RF path, so this is NOT gated on antenna
	// selection — only on radio online (§10: don't trust radio state otherwise) + a known
	// band. No TX guard: hot-switch protection is hardware.
	// "gen" is excluded too: the amp has no general-coverage band, so pushing it only
	// draws a rejected cmd.
	// It continues under the antenna-mode lock: set_band only selects the ACOM's band
	// memory (no antenna, element or rotator motion, and nothing the lock protects),
	// the grounded switch already keeps the PA unarmed (PLC grounded gate), and a
	// band kept current means the 1st TX after unlock does not trip the amp.
	if r.cfg.PAFollow.Enabled && in.RadioOnline && knownBand(in.RadioBand) && in.RadioBand != "gen" {
		act.SetBand = in.RadioBand
	}

	// Tuner follow (§7.1 soft binding tuner.set_inline ← band_policy, §10 residual):
	// engage the ATU in-line when the selected resource is one of its resources AND the
	// band is non-resonant for that resource (resource_bands, else atu_bands); bypass it
	// otherwise (so leaving a non-resonant band drops the ATU out of line). Gated on radio online + a known band (§10). The ATU engages only while the
	// selected port is one of the tuner's resources. Never while the radio transmits: the
	// switch port change waits for RX (cold-switch above), the in-line change waits with
	// it, so the ATU is never re-keyed mid-TX and never runs ahead of the switch. The TGXL
	// may also ignore a bypass under TX, and the intent is then lost (seen 2026-12-07).
	// Stands down under the antenna-mode lock: the ATU sits behind a grounded switch,
	// so an in-line/bypass relay change is pointless motion; the mqtt layer resets its
	// dedup on unlock so the current intent is re-sent.
	if !in.Locked && r.cfg.TunerFollow.Enabled && len(r.tunerPorts) > 0 && in.RadioOnline && knownBand(in.RadioBand) &&
		in.RadioTX != TXTransmit {
		desired := contains(r.tunerBands[d.Target], in.RadioBand)
		act.SetInline = &desired
	}

	return act
}

// knownBand reports whether band carries tuning information: flexbridge publishes ""
// before a slice is reported and "unknown" for a 0 Hz / out-of-table frequency — both
// mean "no information", never a band to act on. "gen" (HF general coverage) is known.
func knownBand(band string) bool {
	return band != "" && band != "unknown"
}

// contains reports whether s lists v. A nil/empty slice matches nothing.
func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
