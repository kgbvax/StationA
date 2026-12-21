package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"sync"

	"ultrabridge/internal/ub/service"
)

type Server struct {
	ctrl  *service.Controller
	tmpl  *template.Template
	debug *DebugHub
	mu    sync.RWMutex
	seq   int
	chs   map[chan []byte]struct{}
}

func New(ctrl *service.Controller) *Server {
	return NewWithHub(ctrl, NewDebugHub())
}

// NewWithHub builds a Server using the provided DebugHub so the caller can wire
// the same hub into the transport tracer (see cmd/ultrabridge).
func NewWithHub(ctrl *service.Controller, debug *DebugHub) *Server {
	return &Server{
		ctrl:  ctrl,
		tmpl:  template.Must(template.New("index").Parse(indexHTML)),
		debug: debug,
		chs:   make(map[chan []byte]struct{}),
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/refresh", s.handleRefresh)
	mux.HandleFunc("/api/retract", s.handleRetract)
	mux.HandleFunc("/api/frequency", s.handleFrequency)
	mux.HandleFunc("/api/mode", s.handleMode)
	mux.HandleFunc("/api/debug", s.handleDebug)
	mux.HandleFunc("/api/debug/events", s.handleDebugEvents)
	return mux
}

func (s *Server) PublishStatus(state service.State) {
	payload, err := json.Marshal(state)
	if err != nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for ch := range s.chs {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	_ = s.tmpl.Execute(w, s.ctrl.State())
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.ctrl.State())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan []byte, 8)
	s.mu.Lock()
	s.chs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.chs, ch)
		s.mu.Unlock()
		close(ch)
	}()

	writeSSE := func(event string, data []byte) error {
		if _, err := w.Write([]byte("event: " + event + "\n")); err != nil {
			return err
		}
		if _, err := w.Write([]byte("data: ")); err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		if _, err := w.Write([]byte("\n\n")); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	if payload, err := json.Marshal(s.ctrl.State()); err == nil {
		_ = writeSSE("status", payload)
	}
	keepAlive := r.Context().Done()
	for {
		select {
		case <-keepAlive:
			return
		case payload := <-ch:
			if err := writeSSE("status", payload); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.ctrl.Refresh(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.PublishStatus(s.ctrl.State())
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleRetract(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.ctrl.Retract(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.PublishStatus(s.ctrl.State())
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleFrequency(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	freqStr := r.FormValue("frequency")
	mode := r.FormValue("mode")
	freq, err := strconv.Atoi(freqStr)
	if err != nil || freq <= 0 || freq > 65535 {
		http.Error(w, "invalid frequency", http.StatusBadRequest)
		return
	}
	// An empty mode keeps the current direction; SetFrequency refreshes first
	// when the direction is not known yet.
	if err := s.ctrl.SetFrequency(r.Context(), uint16(freq), mode); err != nil {
		controlError(w, err)
		return
	}
	s.PublishStatus(s.ctrl.State())
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mode := r.FormValue("mode")
	if mode == "" {
		http.Error(w, "mode is required", http.StatusBadRequest)
		return
	}
	if err := s.ctrl.SetMode(r.Context(), mode); err != nil {
		controlError(w, err)
		return
	}
	s.PublishStatus(s.ctrl.State())
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleDebug(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.debug.Enabled()})
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch r.FormValue("enabled") {
		case "1", "true", "on":
			s.debug.SetEnabled(true)
		case "0", "false", "off", "":
			s.debug.SetEnabled(false)
		default:
			http.Error(w, "invalid enabled value", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]bool{"enabled": s.debug.Enabled()})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleDebugEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.debug.subscribe()
	defer s.debug.unsubscribe(ch)

	done := r.Context().Done()
	for {
		select {
		case <-done:
			return
		case payload := <-ch:
			if _, err := w.Write([]byte("event: trace\ndata: ")); err != nil {
				return
			}
			if _, err := w.Write(payload); err != nil {
				return
			}
			if _, err := w.Write([]byte("\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// controlError maps a controller error to the HTTP status: 423 Locked for an
// antenna-mode lock refusal (retract still works), 502 for a device failure.
func controlError(w http.ResponseWriter, err error) {
	if errors.Is(err, service.ErrLocked) {
		http.Error(w, err.Error(), http.StatusLocked)
		return
	}
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func methodNotAllowed(w http.ResponseWriter) {
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

const indexHTML = `<!doctype html>
<html>
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>ultrabridge</title>
	<style>
		:root{color-scheme:dark}
		body{font-family:system-ui,-apple-system,sans-serif;max-width:980px;margin:2rem auto;padding:0 1rem;background:linear-gradient(180deg,#08111f,#0b1220 45%,#10192c);color:#e5eefc}
		.card{background:rgba(18,26,43,.92);border:1px solid #24324d;border-radius:18px;padding:1rem 1.2rem;margin-bottom:1rem;box-shadow:0 12px 30px rgba(0,0,0,.25);backdrop-filter:blur(8px)}
		h1{margin:.2rem 0 1rem;display:flex;gap:.75rem;align-items:center;flex-wrap:wrap}
		label{display:block;margin:.5rem 0 .2rem;color:#9fb3d1}
		input,select,button{font:inherit;border-radius:12px;border:1px solid #2d3d5b;background:#0f1726;color:#e5eefc;padding:.75rem .95rem}
		input,select{width:100%;box-sizing:border-box}
		button{cursor:pointer;background:linear-gradient(180deg,#2d6bff,#2456cc);border-color:#2456cc;font-weight:650}
		button.secondary{background:#334155;border-color:#475569}
		button.mode{background:#172033;border-color:#2d3d5b}
		button.mode.active{background:linear-gradient(180deg,#2d6bff,#2456cc);border-color:#2456cc}
		button.band,button.nudge{background:#172033;border-color:#2d3d5b}
		button.nudge{min-width:3.6rem}
		.row{display:grid;grid-template-columns:repeat(auto-fit,minmax(190px,1fr));gap:1rem}
		.row-inline{display:flex;flex-wrap:wrap;gap:.75rem;align-items:center}
		.kv{padding:.25rem 0}
		.value{font-size:1.35rem;font-weight:750;letter-spacing:.2px}
		.muted{color:#9fb3d1}
		.pill{display:inline-flex;align-items:center;gap:.45rem;padding:.32rem .72rem;border-radius:999px;background:#0f1726;border:1px solid #2d3d5b;color:#9fb3d1;font-size:.88rem}
		.dot{width:.62rem;height:.62rem;border-radius:999px;background:#6b7280;display:inline-block}
		.dot.ok{background:#22c55e}.dot.warn{background:#f59e0b}.dot.bad{background:#ef4444}
		.toolbar{display:flex;flex-wrap:wrap;gap:.75rem;align-items:center;justify-content:space-between}
		.status-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:1rem}
		.actions{display:grid;gap:1rem}
		.foot{display:flex;justify-content:space-between;gap:1rem;flex-wrap:wrap}
		.small{font-size:.9rem}
		.hidden{display:none}
		input:disabled,button:disabled{opacity:.5;cursor:not-allowed}
	</style>
</head>
<body>
	<div class="toolbar">
		<h1>ultrabridge <span id="live-pill" class="pill"><span class="dot {{if .Offline}}bad{{else}}ok{{end}}"></span><span id="live-state">{{if .Offline}}offline{{else}}live{{end}}</span></span></h1>
		<div class="pill">Live updates <span id="refresh-count">SSE</span></div>
	</div>

	<div class="card status-grid">
		<div class="kv"><div class="muted">Frequency</div><div class="value" id="frequency">{{.FrequencyKHz}} kHz</div></div>
		<div class="kv"><div class="muted">Band</div><div class="value" id="band">{{.BandName}}</div></div>
		<div class="kv {{if not .MotorsMoving}}hidden{{end}}" id="moving-card"><div class="muted">Motors moving</div><div class="value" id="moving">{{.MotorsMoving}}</div></div>
		<div class="kv"><div class="muted">Mode</div><div class="value" id="mode">{{.ModeName}}</div></div>
		<div class="kv {{if not .Offline}}hidden{{end}}" id="offline-card"><div class="muted">Offline</div><div class="value" id="offline">{{.Offline}}</div></div>
		<div class="kv {{if not .Lock}}hidden{{end}}" id="lock-card"><div class="muted">Antenna mode lock</div><div class="value" id="lock" style="color:#f59e0b">{{.Lock}}</div><div class="muted small">extends refused; retract only</div></div>
	</div>

	<div class="card actions">
		<div>
			<label>Band (IARU R1 centre)</label>
			<div class="row-inline"><button class="band" type="button" onclick="setBand(14175)">20m</button><button class="band" type="button" onclick="setBand(18118)">17m</button><button class="band" type="button" onclick="setBand(21225)">15m</button><button class="band" type="button" onclick="setBand(24940)">12m</button><button class="band" type="button" onclick="setBand(28850)">10m</button><button class="band" type="button" onclick="setBand(51000)">6m</button></div>
		</div>

		<div>
			<label>Frequency (kHz)</label>
			<div class="row-inline"><button class="nudge" type="button" onclick="nudgeFrequency(-25)">&minus;25</button><input id="frequency-input" type="number" min="1" max="65535" step="25" value="{{.FrequencyKHz}}" style="width:auto;max-width:11rem"><button class="nudge" type="button" onclick="nudgeFrequency(25)">+25</button><button id="freq-btn" type="button" onclick="setFrequency()">Set</button></div>
		</div>

		<div>
			<label>Mode</label>
			<div class="row-inline"><button id="mode-forward" class="mode {{if eq .ModeName "forward"}}active{{end}}" type="button" data-mode="forward" onclick="setMode('forward')">forward</button><button id="mode-reverse" class="mode {{if eq .ModeName "reverse"}}active{{end}}" type="button" data-mode="reverse" onclick="setMode('reverse')">reverse</button><button id="mode-bidirectional" class="mode {{if eq .ModeName "bidirectional"}}active{{end}}" type="button" data-mode="bidirectional" onclick="setMode('bidirectional')">bidirectional</button></div>
		</div>

		<div class="row">
			<button class="secondary" type="button" onclick="retract()">Retract</button>
			<a class="pill small" href="/api/status" style="text-decoration:none;align-self:center">JSON status</a>
		</div>
	</div>

	<div class="card">
		<div class="toolbar">
			<strong>UltraBeam debug log</strong>
			<label class="pill" style="cursor:pointer"><input type="checkbox" id="debug-toggle" onchange="toggleDebug()" style="width:auto;margin:0 .45rem 0 0"> stream tx/rx</label>
		</div>
		<pre id="debug-log" class="hidden" style="margin:.8rem 0 0;max-height:18rem;overflow:auto;background:#0b1220;border:1px solid #24324d;border-radius:12px;padding:.6rem .75rem;font-size:.82rem;line-height:1.4;white-space:pre-wrap;word-break:break-word"></pre>
	</div>

	<div class="foot muted small">
		<div>Updated <span id="updated">{{.UpdatedAt.Format "2006-01-02 15:04:05"}}</span></div>
	</div>

	<script>
		const refreshFields = (data) => {
			const set = (id, value) => { const el = document.getElementById(id); if (el) el.textContent = value; };
			set('frequency', data.frequency_khz + ' kHz');
			set('band', data.band_name || 'unknown');
			set('moving', data.motors_moving ? 'true' : 'false');
			set('mode', data.mode_name || 'unknown');
			set('offline', data.offline ? 'true' : 'false');
			set('lock', data.lock || '');
			set('updated', data.updated_at ? new Date(data.updated_at).toLocaleString() : '');

			const movingCard = document.getElementById('moving-card');
			if (movingCard) movingCard.classList.toggle('hidden', !data.motors_moving);
			const offlineCard = document.getElementById('offline-card');
			if (offlineCard) offlineCard.classList.toggle('hidden', !data.offline);
			const lockCard = document.getElementById('lock-card');
			if (lockCard) lockCard.classList.toggle('hidden', !data.lock);
			// Antenna-mode lock: every extend control is refused (423) — grey them out.
			const noExtend = data.motors_moving || !!data.lock;

			const freqInput = document.getElementById('frequency-input');
			if (freqInput) {
				freqInput.disabled = noExtend;
				if (document.activeElement !== freqInput && typeof data.frequency_khz === 'number') {
					freqInput.value = data.frequency_khz;
				}
			}
			const freqBtn = document.getElementById('freq-btn');
			if (freqBtn) freqBtn.disabled = noExtend;
			const modeButtons = document.querySelectorAll('button.mode');
			modeButtons.forEach(btn => {
				btn.disabled = noExtend;
				btn.classList.toggle('active', btn.getAttribute('data-mode') === data.mode_name);
			});
			document.querySelectorAll('button.band, button.nudge').forEach(btn => {
				btn.disabled = noExtend;
			});

			const live = document.getElementById('live-state');
			const pillDot = document.querySelector('#live-pill .dot');
			if (live && pillDot) {
				live.textContent = data.offline ? 'offline' : 'live';
				pillDot.className = 'dot ' + (data.offline ? 'bad' : (data.motors_moving ? 'warn' : 'ok'));
			}
		};

		const source = new EventSource('/api/events');
		source.addEventListener('status', (event) => {
			try {
				refreshFields(JSON.parse(event.data));
			} catch (e) {
				console.error('bad SSE payload', e);
			}
		});
		source.onerror = () => {
			const live = document.getElementById('live-state');
			const pillDot = document.querySelector('#live-pill .dot');
			if (live && pillDot) {
				live.textContent = 'reconnecting';
				pillDot.className = 'dot warn';
			}
		};

		const postFrequency = async (frequency, mode) => {
			const body = new URLSearchParams();
			body.set('frequency', String(frequency));
			body.set('mode', mode);
			const res = await fetch('/api/frequency', {
				method: 'POST',
				headers: {'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8'},
				body: body.toString(),
			});
			if (!res.ok) {
				throw new Error(await res.text());
			}
		};

		const postMode = async (mode) => {
			const body = new URLSearchParams();
			body.set('mode', mode);
			const res = await fetch('/api/mode', {
				method: 'POST',
				headers: {'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8'},
				body: body.toString(),
			});
			if (!res.ok) {
				throw new Error(await res.text());
			}
		};

		const currentFrequency = () => {
			const input = document.getElementById('frequency-input');
			return input ? input.value : '';
		};

		const setFrequency = async () => {
			await postFrequency(currentFrequency(), document.querySelector('#live-state')?.textContent === 'offline' ? 'forward' : getCurrentMode());
		};

		const modeForFrequency = () =>
			document.querySelector('#live-state')?.textContent === 'offline' ? 'forward' : getCurrentMode();

		const applyFrequency = async (khz) => {
			khz = Math.max(1, Math.min(65535, Math.round(khz)));
			const input = document.getElementById('frequency-input');
			if (input) input.value = khz;
			await postFrequency(khz, modeForFrequency());
		};

		const setBand = async (khz) => { await applyFrequency(khz); };

		const nudgeFrequency = async (delta) => {
			const cur = parseInt(currentFrequency(), 10);
			await applyFrequency((Number.isFinite(cur) ? cur : 0) + delta);
		};

		const getCurrentMode = () => {
			const active = document.querySelector('button.mode.active');
			return active ? active.getAttribute('data-mode') || 'forward' : 'forward';
		};

		const setMode = async (mode) => {
			await postMode(mode);
		};

		const retract = async () => {
			const res = await fetch('/api/retract', {method: 'POST'});
			if (!res.ok) throw new Error(await res.text());
		};

		let debugSource = null;
		const debugLogEl = () => document.getElementById('debug-log');
		const appendTrace = (t) => {
			const el = debugLogEl();
			if (!el) return;
			const arrow = t.dir === 'tx' ? '\u2192' : '\u2190';
			const name = t.name || ('0x' + (t.com || 0).toString(16));
			const data = t.data ? '  ' + t.data : '';
			const err = t.err ? '  ERR: ' + t.err : '';
			el.textContent += t.at + '  ' + arrow + ' ' + t.dir.toUpperCase() + ' ' + name + data + err + '\n';
			const lines = el.textContent.split('\n');
			if (lines.length > 300) el.textContent = lines.slice(lines.length - 300).join('\n');
			el.scrollTop = el.scrollHeight;
		};
		const openDebugStream = () => {
			if (debugSource) return;
			debugSource = new EventSource('/api/debug/events');
			debugSource.addEventListener('trace', (e) => {
				try { appendTrace(JSON.parse(e.data)); } catch (_) {}
			});
		};
		const closeDebugStream = () => {
			if (debugSource) { debugSource.close(); debugSource = null; }
		};
		const toggleDebug = async () => {
			const on = document.getElementById('debug-toggle').checked;
			try {
				await fetch('/api/debug', {
					method: 'POST',
					headers: {'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8'},
					body: 'enabled=' + (on ? '1' : '0'),
				});
			} catch (_) {}
			const el = debugLogEl();
			if (on) { if (el) el.classList.remove('hidden'); openDebugStream(); }
			else { closeDebugStream(); }
		};

		fetch('/api/debug').then(r => r.json()).then(d => {
			const cb = document.getElementById('debug-toggle');
			if (cb && d && d.enabled) {
				cb.checked = true;
				const el = debugLogEl();
				if (el) el.classList.remove('hidden');
				openDebugStream();
			}
		}).catch(() => {});

		window.setFrequency = setFrequency;
		window.setMode = setMode;
		window.retract = retract;
		window.toggleDebug = toggleDebug;
		window.setBand = setBand;
		window.nudgeFrequency = nudgeFrequency;
	</script>
</body>
</html>`
