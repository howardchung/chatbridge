package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	qrcode "github.com/skip2/go-qrcode"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"chatbridge/internal/relay"
)

type activeLogin struct {
	id       string
	platform string
	proc     bridgev2.LoginProcess
}

type Server struct {
	hub *relay.Hub

	mu     sync.Mutex
	logins map[string]*activeLogin
}

func NewServer(hub *relay.Hub) *Server {
	return &Server{
		hub:    hub,
		logins: make(map[string]*activeLogin),
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type stepResponse struct {
	LoginID      string                        `json:"login_id"`
	Type         bridgev2.LoginStepType        `json:"type"`
	StepID       string                        `json:"step_id"`
	Instructions string                        `json:"instructions,omitempty"`
	QRDataURI    string                        `json:"qr_data_uri,omitempty"`
	WaitData     string                        `json:"wait_data,omitempty"`
	UserInput    *bridgev2.LoginUserInputParams `json:"user_input,omitempty"`
	Cookies      *bridgev2.LoginCookiesParams   `json:"cookies,omitempty"`
	Complete     *bridgev2.LoginCompleteParams  `json:"complete,omitempty"`
}

func toStepResponse(loginID string, step *bridgev2.LoginStep) stepResponse {
	resp := stepResponse{
		LoginID:      loginID,
		Type:         step.Type,
		StepID:       step.StepID,
		Instructions: step.Instructions.String(),
		UserInput:    step.UserInputParams,
		Cookies:      step.CookiesParams,
		Complete:     step.CompleteParams,
	}
	if step.DisplayAndWaitParams != nil {
		resp.WaitData = step.DisplayAndWaitParams.Data
		if step.DisplayAndWaitParams.Type == bridgev2.LoginDisplayTypeQR && step.DisplayAndWaitParams.Data != "" {
			if png, err := qrcode.Encode(step.DisplayAndWaitParams.Data, qrcode.Medium, 256); err == nil {
				resp.QRDataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
			}
		}
	}
	return resp
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	serveSetup := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/setup" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(setupHTML))
	}
	mux.HandleFunc("GET /", serveSetup)
	mux.HandleFunc("GET /setup", serveSetup)

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "mode": "single-binary-go"})
	})

	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		bridges := map[string]any{}
		for _, name := range []string{"discord", "meta", "signal"} {
			entry := s.hub.Bridges[name]
			if entry == nil {
				continue
			}
			cached := entry.Bridge.GetAllCachedUserLogins()
			logins := make([]map[string]any, 0, len(cached))
			for _, l := range cached {
				logins = append(logins, map[string]any{
					"id":   string(l.ID),
					"name": l.RemoteName,
				})
			}
			rawFlows := entry.Network.GetLoginFlows()
			flows := make([]map[string]string, 0, len(rawFlows))
			for _, f := range rawFlows {
				if strings.HasPrefix(f.ID, "DEBUG_") {
					continue
				}
				flows = append(flows, map[string]string{
					"id":          f.ID,
					"name":        f.Name.String(),
					"description": f.Description.String(),
				})
			}
			bridges[name] = map[string]any{
				"label":    entry.Label,
				"loggedIn": len(logins) > 0,
				"logins":   logins,
				"flows":    flows,
			}
		}
		writeJSON(w, 200, map[string]any{
			"bridges":       bridges,
			"rooms":         s.hub.ListRooms(ctx),
			"users":         s.hub.ListUsers(ctx),
			"forwards":      s.hub.State.ListForwards(),
			"redactSenders": s.hub.State.ListRedactSenders(),
		})
	})

	mux.HandleFunc("POST /api/auth/{platform}/start", func(w http.ResponseWriter, r *http.Request) {
		platform := r.PathValue("platform")
		entry := s.hub.Bridges[platform]
		if entry == nil {
			writeJSON(w, 404, map[string]string{"error": "unknown bridge"})
			return
		}
		var body struct {
			FlowID string `json:"flowId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}

		ctx := r.Context()
		user, err := entry.Bridge.GetUserByMXID(ctx, relay.BotUserID)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		proc, err := entry.Network.CreateLogin(ctx, user, body.FlowID)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		step, err := proc.Start(ctx)
		if err != nil {
			proc.Cancel()
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}

		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		loginID := hex.EncodeToString(buf)

		if step.Type != bridgev2.LoginStepTypeComplete {
			s.mu.Lock()
			s.logins[loginID] = &activeLogin{id: loginID, platform: platform, proc: proc}
			s.mu.Unlock()
		}

		writeJSON(w, 200, toStepResponse(loginID, step))
	})

	mux.HandleFunc("POST /api/auth/{platform}/step", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			LoginID  string            `json:"loginId"`
			StepType string            `json:"stepType"`
			Payload  map[string]string `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}

		s.mu.Lock()
		al := s.logins[body.LoginID]
		s.mu.Unlock()
		if al == nil {
			writeJSON(w, 404, map[string]string{"error": "login session expired or not found"})
			return
		}

		var (
			step *bridgev2.LoginStep
			err  error
		)
		ctx := r.Context()

		switch body.StepType {
		case "display_and_wait":
			p, ok := al.proc.(bridgev2.LoginProcessDisplayAndWait)
			if !ok {
				writeJSON(w, 400, map[string]string{"error": "login process does not support display_and_wait"})
				return
			}
			step, err = p.Wait(ctx)
		case "user_input":
			p, ok := al.proc.(bridgev2.LoginProcessUserInput)
			if !ok {
				writeJSON(w, 400, map[string]string{"error": "login process does not support user_input"})
				return
			}
			step, err = p.SubmitUserInput(ctx, body.Payload)
		case "cookies":
			p, ok := al.proc.(bridgev2.LoginProcessCookies)
			if !ok {
				writeJSON(w, 400, map[string]string{"error": "login process does not support cookies"})
				return
			}
			step, err = p.SubmitCookies(ctx, body.Payload)
		default:
			writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("unsupported step type: %s", body.StepType)})
			return
		}

		if err != nil {
			al.proc.Cancel()
			s.mu.Lock()
			delete(s.logins, body.LoginID)
			s.mu.Unlock()
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}

		if step.Type == bridgev2.LoginStepTypeComplete {
			s.mu.Lock()
			delete(s.logins, body.LoginID)
			s.mu.Unlock()
		}

		writeJSON(w, 200, toStepResponse(body.LoginID, step))
	})

	mux.HandleFunc("POST /api/auth/{platform}/logout", func(w http.ResponseWriter, r *http.Request) {
		platform := r.PathValue("platform")
		entry := s.hub.Bridges[platform]
		if entry == nil {
			writeJSON(w, 404, map[string]string{"error": "unknown bridge"})
			return
		}
		var body struct {
			LoginID string `json:"loginId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		login := entry.Bridge.GetCachedUserLoginByID(networkid.UserLoginID(body.LoginID))
		if login != nil {
			login.Logout(context.Background())
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /api/sync", func(w http.ResponseWriter, r *http.Request) {
		s.hub.SyncPortals(r.Context())
		writeJSON(w, 200, map[string]any{"ok": true, "rooms": s.hub.ListRooms(r.Context())})
	})

	mux.HandleFunc("GET /api/forwards/export", func(w http.ResponseWriter, r *http.Request) {
		raw, err := s.hub.State.MarshalPrettyJSON()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="forwards.json"`)
		w.WriteHeader(200)
		_, _ = w.Write(raw)
	})

	mux.HandleFunc("POST /api/forwards", func(w http.ResponseWriter, r *http.Request) {
		var pair relay.ForwardPair
		if err := json.NewDecoder(r.Body).Decode(&pair); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if strings.TrimSpace(pair.RoomA) == "" || strings.TrimSpace(pair.RoomB) == "" {
			writeJSON(w, 400, map[string]string{"error": "roomA and roomB are required"})
			return
		}
		created, err := s.hub.State.AddForward(pair)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, created)
	})

	mux.HandleFunc("POST /api/redact", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SenderID string `json:"senderId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		id := strings.TrimSpace(body.SenderID)
		if id == "" {
			writeJSON(w, 400, map[string]string{"error": "senderId is required"})
			return
		}
		if err := s.hub.State.AddRedactSender(id); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, map[string]any{"ok": true, "redactSenders": s.hub.State.ListRedactSenders()})
	})

	mux.HandleFunc("DELETE /api/redact/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ok, err := s.hub.State.RemoveRedactSender(id)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, 404, map[string]bool{"ok": false})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("DELETE /api/forwards/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ok, err := s.hub.State.RemoveForward(id)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, 404, map[string]bool{"ok": false})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	setupPassword := os.Getenv("SETUP_PASSWORD")
	if setupPassword == "" {
		return mux
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mux.ServeHTTP(w, r)
			return
		}
		_, pass, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(setupPassword)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Chatbridge Setup"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

const setupHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Chatbridge Setup</title>
  <style>
    :root { font-family: system-ui, -apple-system, sans-serif; color-scheme: dark; }
    body { margin: 0 auto; background: #0f1117; color: #e6e8ef; padding: 24px; max-width: 1080px; }
    h1 { margin: 0 0 6px; font-size: 1.6rem; }
    .sub { color: #9aa3b2; margin-bottom: 24px; font-size: 0.92rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 16px; margin-bottom: 24px; }
    .card { background: #181c25; border: 1px solid #2a3142; border-radius: 10px; padding: 16px; }
    .card h2 { margin: 0 0 10px; font-size: 1.1rem; display: flex; align-items: center; justify-content: space-between; }
    .badge { font-size: 0.75rem; padding: 3px 8px; border-radius: 999px; font-weight: 600; }
    .ok { background: #163d2a; color: #5ee39a; }
    .warn { background: #3f3014; color: #f6c453; }
    .err { background: #441c1f; color: #ff7b86; }
    button { background: #3b82f6; color: #fff; border: 0; border-radius: 6px; padding: 8px 12px; cursor: pointer; font-weight: 600; font-size: 0.88rem; }
    button:hover { background: #2563eb; }
    button.secondary { background: #2a3142; color: #d4daf0; }
    button.danger { background: #991b1b; }
    input, select { width: 100%; box-sizing: border-box; background: #0f1117; color: #e6e8ef; border: 1px solid #2e374a; border-radius: 6px; padding: 8px; margin: 6px 0 10px; font-family: inherit; }
    .qr-box { background: #fff; padding: 10px; border-radius: 8px; display: inline-block; margin: 10px 0; }
    .qr-box img { display: block; width: 220px; height: 220px; }
    .row { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; }
    .pair-item { display: flex; justify-content: space-between; align-items: center; padding: 10px; background: #12151d; border: 1px solid #252c3b; border-radius: 8px; margin-bottom: 8px; gap: 12px; }
    .muted { color: #8c96a8; font-size: 0.85rem; }
    pre { background: #0b0d12; padding: 10px; border-radius: 6px; overflow: auto; font-size: 0.78rem; max-height: 180px; }
    .step-box { margin-top: 12px; padding-top: 12px; border-top: 1px solid #2a3142; }
  </style>
</head>
<body>
  <h1>Chatbridge Control Panel</h1>
  <div class="sub">Single Go binary — in-process Mautrix Discord, Messenger &amp; Signal relay. Zero Matrix homeserver, zero Docker.</div>

  <div class="grid">
    <div class="card">
      <h2>Discord <span class="badge warn" id="status-discord">Loading...</span></h2>
      <div class="muted" id="info-discord"></div>
      <div class="row" style="margin-top:12px;" id="actions-discord"></div>
      <div class="step-box" id="flow-discord" style="display:none;"></div>
    </div>

    <div class="card">
      <h2>Messenger <span class="badge warn" id="status-meta">Loading...</span></h2>
      <div class="muted" id="info-meta"></div>
      <div class="row" style="margin-top:12px;" id="actions-meta"></div>
      <div class="step-box" id="flow-meta" style="display:none;"></div>
    </div>

    <div class="card">
      <h2>Signal <span class="badge warn" id="status-signal">Loading...</span></h2>
      <div class="muted" id="info-signal"></div>
      <div class="row" style="margin-top:12px;" id="actions-signal"></div>
      <div class="step-box" id="flow-signal" style="display:none;"></div>
    </div>
  </div>

  <div class="card">
    <h2>Chat Forwarding Pairs <span class="row"><button class="secondary" onclick="window.location='/api/forwards/export'">Export forwards.json</button><button class="secondary" onclick="syncAndRefresh()">Refresh Chats</button></span></h2>
    <div id="forwards-list" style="margin-bottom:16px;"></div>

    <div class="step-box">
      <div class="muted" style="margin-bottom:8px;">Pair any two synced chats for bidirectional relaying:</div>
      <div class="grid" style="margin-bottom:8px;">
        <div>
          <label class="muted">Chat A</label>
          <select id="roomA"></select>
        </div>
        <div>
          <label class="muted">Chat B</label>
          <select id="roomB"></select>
        </div>
      </div>
      <button onclick="addForward()">Add Forwarding Pair</button>
    </div>
  </div>

  <div class="card" style="margin-top:24px;">
    <h2>Redacted Users</h2>
    <div id="redact-list" style="margin-bottom:16px;"></div>
    <div class="step-box">
      <div class="muted" style="margin-bottom:8px;">Hide message contents from a specific user (replaced with "&lt;Name&gt; sent a message."):</div>
      <div class="grid" style="margin-bottom:8px;">
        <div>
          <label class="muted">Pick known user</label>
          <select id="redactUserSelect"></select>
        </div>
        <div>
          <label class="muted">Or enter user ID (e.g. signal:&lt;uuid&gt;)</label>
          <input id="redactUserInput" placeholder="signal:c5009701-43b0-4a6a-875a-204b140019d1" />
        </div>
      </div>
      <button onclick="addRedactSender()">Add Redacted User</button>
    </div>
  </div>

<script>
async function api(path, opts = {}) {
  const res = await fetch(path, { headers: { 'Content-Type': 'application/json' }, ...opts });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || JSON.stringify(data));
  return data;
}

function l10nText(v) {
  if (!v) return '';
  if (typeof v === 'string') return v;
  return v.text || '';
}

function setBadge(el, text, cls) {
  el.textContent = text;
  el.className = 'badge ' + cls;
}

async function syncAndRefresh() {
  try {
    await api('/api/sync', { method: 'POST' });
  } catch (e) {
    console.error(e);
  }
  await refreshAll();
}

async function refreshAll() {
  try {
    const status = await api('/api/status');

    for (const p of ['discord', 'meta', 'signal']) {
      const info = status.bridges[p];
      if (!info) continue;
      const badge = document.getElementById('status-' + p);
      const infoEl = document.getElementById('info-' + p);
      const actionsEl = document.getElementById('actions-' + p);

      if (info.loggedIn) {
        setBadge(badge, 'Connected', 'ok');
        infoEl.innerHTML = info.logins.map(l =>
          '<div>Connected: <b>' + (l.name || l.id) + '</b> ' +
          '<button class="danger" style="padding:2px 6px;font-size:0.75rem;" onclick="logout(\'' + p + '\', \'' + l.id + '\')">Logout</button></div>'
        ).join('');
      } else {
        setBadge(badge, 'Not connected', 'warn');
        infoEl.textContent = 'Choose a login method below:';
      }

      actionsEl.innerHTML = (info.flows || []).map(f =>
        '<button onclick="startFlow(\'' + p + '\', \'' + f.id + '\')">' + (f.name || f.id) + '</button>'
      ).join('');
    }

    const rooms = status.rooms || [];
    const roomMap = new Map(rooms.map(r => [r.roomId, r]));
    const opts = rooms.map(r => '<option value="' + r.roomId + '">[' + r.source + '] ' + r.name + '</option>').join('');
    document.getElementById('roomA').innerHTML = '<option value="">-- Select a chat --</option>' + opts;
    document.getElementById('roomB').innerHTML = '<option value="">-- Select a chat --</option>' + opts;

    const fwds = status.forwards || [];
    const listEl = document.getElementById('forwards-list');
    if (fwds.length === 0) {
      listEl.innerHTML = '<div class="muted">No forwarding pairs yet. Connect your accounts above, then pair two chats below.</div>';
    } else {
      listEl.innerHTML = fwds.map(f => {
        const a = roomMap.get(f.roomA);
        const b = roomMap.get(f.roomB);
        const labelA = a ? '[' + a.source + '] ' + a.name : f.roomA;
        const labelB = b ? '[' + b.source + '] ' + b.name : f.roomB;
        return '<div class="pair-item"><div><b>' + labelA + '</b> &harr; <b>' + labelB + '</b></div>' +
          '<button class="danger" onclick="removeForward(\'' + f.id + '\')">Remove</button></div>';
      }).join('');
    }
    const users = status.users || [];
    const userMap = new Map(users.map(u => [u.userId, u]));
    const userOpts = users.map(u => '<option value="' + u.userId + '">[' + u.source + '] ' + u.name + '</option>').join('');
    document.getElementById('redactUserSelect').innerHTML = '<option value="">-- Select a user --</option>' + userOpts;

    const redacted = status.redactSenders || [];
    const redactEl = document.getElementById('redact-list');
    if (redacted.length === 0) {
      redactEl.innerHTML = '<div class="muted">No redacted users configured.</div>';
    } else {
      redactEl.innerHTML = redacted.map(uid => {
        const u = userMap.get(uid);
        const label = u ? '[' + u.source + '] ' + u.name + ' <span class="muted">(' + uid + ')</span>' : uid;
        return '<div class="pair-item"><div><b>' + label + '</b></div>' +
          '<button class="danger" onclick="removeRedactSender(\'' + uid + '\')">Remove</button></div>';
      }).join('');
    }
  } catch (e) {
    console.error(e);
  }
}

async function startFlow(platform, flowId) {
  const box = document.getElementById('flow-' + platform);
  box.style.display = 'block';
  box.innerHTML = '<div class="muted">Starting ' + flowId + '...</div>';
  try {
    const step = await api('/api/auth/' + platform + '/start', {
      method: 'POST',
      body: JSON.stringify({ flowId }),
    });
    renderStep(platform, step);
  } catch (e) {
    box.innerHTML = '<div class="badge err">' + e.message + '</div>';
  }
}

function renderStep(platform, step) {
  const box = document.getElementById('flow-' + platform);
  if (step.type === 'complete') {
    box.innerHTML = '<div class="badge ok">Connected!</div>';
    refreshAll();
    return;
  }

  let html = step.instructions ? '<div class="muted" style="margin-bottom:8px;">' + step.instructions + '</div>' : '';

  if (step.type === 'display_and_wait') {
    if (step.qr_data_uri) {
      html += '<div class="qr-box"><img src="' + step.qr_data_uri + '" alt="QR Code" /></div>';
    } else if (step.wait_data) {
      html += '<pre>' + step.wait_data + '</pre>';
    }
    html += '<div class="muted">Waiting for confirmation...</div>';
    box.innerHTML = html;

    api('/api/auth/' + platform + '/step', {
      method: 'POST',
      body: JSON.stringify({ loginId: step.login_id, stepType: 'display_and_wait', payload: {} }),
    }).then(next => renderStep(platform, next))
      .catch(e => { box.innerHTML = '<div class="badge err">' + e.message + '</div>'; });
    return;
  }

  if (step.type === 'user_input') {
    const fields = step.user_input?.fields || [];
    html += fields.map(f => {
      const label = l10nText(f.name) || f.id;
      const desc = l10nText(f.description);
      return '<label class="muted">' + label + (desc ? ' — ' + desc : '') + '</label>' +
        '<input type="' + (f.type === 'password' ? 'password' : 'text') + '" data-field="' + f.id + '" />';
    }).join('');
    html += '<button onclick="submitInput(\'' + platform + '\', \'' + step.login_id + '\', \'user_input\')">Continue</button>';
    box.innerHTML = html;
    return;
  }

  if (step.type === 'cookies') {
    const fields = step.cookies?.fields || [];
    html += fields.map(f =>
      '<label class="muted">' + f.id + (f.required ? ' *' : '') + '</label>' +
      '<input type="text" data-field="' + f.id + '" placeholder="' + f.id + '" />'
    ).join('');
    html += '<button onclick="submitInput(\'' + platform + '\', \'' + step.login_id + '\', \'cookies\')">Submit Cookies</button>';
    box.innerHTML = html;
    return;
  }

  box.innerHTML = '<pre>' + JSON.stringify(step, null, 2) + '</pre>';
}

async function submitInput(platform, loginId, stepType) {
  const box = document.getElementById('flow-' + platform);
  const payload = {};
  box.querySelectorAll('[data-field]').forEach(el => {
    if (el.value.trim()) payload[el.dataset.field] = el.value.trim();
  });
  try {
    const next = await api('/api/auth/' + platform + '/step', {
      method: 'POST',
      body: JSON.stringify({ loginId, stepType, payload }),
    });
    renderStep(platform, next);
  } catch (e) {
    box.innerHTML = '<div class="badge err">' + e.message + '</div>';
  }
}

async function logout(platform, loginId) {
  await api('/api/auth/' + platform + '/logout', { method: 'POST', body: JSON.stringify({ loginId }) });
  refreshAll();
}

async function addForward() {
  const roomA = document.getElementById('roomA').value;
  const roomB = document.getElementById('roomB').value;
  if (!roomA || !roomB || roomA === roomB) {
    alert('Select two different chats to pair.');
    return;
  }
  await api('/api/forwards', {
    method: 'POST',
    body: JSON.stringify({ roomA, roomB }),
  });
  refreshAll();
}

async function removeForward(id) {
  await api('/api/forwards/' + encodeURIComponent(id), { method: 'DELETE' });
  refreshAll();
}

async function addRedactSender() {
  const manual = document.getElementById('redactUserInput').value.trim();
  const selected = document.getElementById('redactUserSelect').value;
  const senderId = manual || selected;
  if (!senderId) {
    alert('Select a user or enter a user ID.');
    return;
  }
  await api('/api/redact', {
    method: 'POST',
    body: JSON.stringify({ senderId }),
  });
  document.getElementById('redactUserInput').value = '';
  refreshAll();
}

async function removeRedactSender(id) {
  await api('/api/redact/' + encodeURIComponent(id), { method: 'DELETE' });
  refreshAll();
}

refreshAll();
</script>
</body>
</html>`
