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

	htmlPath := os.Getenv("SETUP_HTML")
	if htmlPath == "" {
		htmlPath = "web/setup.html"
	}

	serveSetup := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/setup" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, htmlPath)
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

