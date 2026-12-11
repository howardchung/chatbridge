package relay

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type recordedPut struct {
	path    string
	auth    string
	branch  string
	sha     string
	hasSHA  bool
	msg     string
	content []byte
}

func TestAddForwardCommitsToGitHubSkipCI(t *testing.T) {
	var puts []recordedPut
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Authorization = %q, want Bearer test-token", r.Header.Get("Authorization"))
		}
		switch r.Method {
		case http.MethodGet:
			if !strings.Contains(r.URL.RawQuery, "ref=master") {
				t.Errorf("GET query = %q, want ref=master", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"sha":"abc123","encoding":"base64","content":"e30K"}`)
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("decode PUT body: %v (%s)", err, raw)
			}
			decoded, err := base64.StdEncoding.DecodeString(body["content"].(string))
			if err != nil {
				t.Fatalf("decode content: %v", err)
			}
			rec := recordedPut{path: r.URL.Path, auth: r.Header.Get("Authorization"), content: decoded}
			rec.branch, _ = body["branch"].(string)
			rec.msg, _ = body["message"].(string)
			if v, ok := body["sha"]; ok {
				rec.hasSHA = true
				rec.sha, _ = v.(string)
			}
			puts = append(puts, rec)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"content":{"sha":"def456"}}`)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_TOKEN", "test-token")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_REPO", "howardchung/chatbridge")
	t.Setenv("GITHUB_BRANCH", "master")
	t.Setenv("GITHUB_FORWARDS_PATH", "forwards.json")

	path := filepath.Join(t.TempDir(), "forwards.json")
	st, err := LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.AddForward(ForwardPair{RoomA: "meta:111", RoomB: "discord:222"})
	if err != nil {
		t.Fatalf("AddForward: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected generated ID")
	}
	if len(puts) != 1 {
		t.Fatalf("expected 1 PUT, got %d", len(puts))
	}
	put := puts[0]
	if put.path != "/repos/howardchung/chatbridge/contents/forwards.json" {
		t.Errorf("PUT path = %q", put.path)
	}
	if put.branch != "master" {
		t.Errorf("branch = %q", put.branch)
	}
	if !put.hasSHA || put.sha != "abc123" {
		t.Errorf("sha = %q has=%v, want abc123", put.sha, put.hasSHA)
	}
	if !strings.Contains(put.msg, "[skip ci]") {
		t.Errorf("message %q missing [skip ci]", put.msg)
	}
	if !strings.Contains(put.msg, "meta:111") || !strings.Contains(put.msg, "discord:222") {
		t.Errorf("message %q missing pair description", put.msg)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(put.content) != string(onDisk) {
		t.Errorf("committed content %q != file %q", put.content, onDisk)
	}
}

func TestAddForwardCreatesFileOnGitHubWhenMissing(t *testing.T) {
	var putBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Not Found"}`)
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &putBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"content":{"sha":"newsha"}}`)
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_TOKEN", "test-token")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_REPO", "howardchung/chatbridge")
	t.Setenv("GITHUB_BRANCH", "master")
	t.Setenv("GITHUB_FORWARDS_PATH", "forwards.json")

	st, err := LoadState(filepath.Join(t.TempDir(), "forwards.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRedactSender("signal:abc"); err != nil {
		t.Fatalf("AddRedactSender: %v", err)
	}
	if putBody == nil {
		t.Fatal("expected PUT")
	}
	// sha is sent as "" (present but empty) or omitted; create must not send a stale sha.
	if sha, _ := putBody["sha"].(string); sha != "" {
		t.Errorf("expected no sha on create, got %q", sha)
	}
	msg, _ := putBody["message"].(string)
	if !strings.Contains(msg, "[skip ci]") {
		t.Errorf("message %q missing [skip ci]", msg)
	}
}

func TestNoTokenSkipsGitHub(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_API_URL", srv.URL)

	st, err := LoadState(filepath.Join(t.TempDir(), "forwards.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddForward(ForwardPair{RoomA: "meta:1", RoomB: "discord:2"}); err != nil {
		t.Fatalf("AddForward without token: %v", err)
	}
	if called {
		t.Error("GitHub API called despite no token configured")
	}
}

func TestRemoveForwardCommitsToGitHub(t *testing.T) {
	puts := 0
	var lastMsg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"sha":"abc123","encoding":"base64","content":"e30K"}`)
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			var body map[string]string
			_ = json.Unmarshal(raw, &body)
			lastMsg = body["message"]
			puts++
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_TOKEN", "test-token")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_REPO", "howardchung/chatbridge")
	t.Setenv("GITHUB_BRANCH", "master")
	t.Setenv("GITHUB_FORWARDS_PATH", "forwards.json")

	st, err := LoadState(filepath.Join(t.TempDir(), "forwards.json"))
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.AddForward(ForwardPair{ID: "pair1", RoomA: "meta:1", RoomB: "discord:2"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := st.RemoveForward(created.ID)
	if err != nil || !ok {
		t.Fatalf("RemoveForward ok=%v err=%v", ok, err)
	}
	if puts != 2 {
		t.Errorf("expected 2 PUTs (add+remove), got %d", puts)
	}
	if !strings.Contains(lastMsg, "remove forward pair1") || !strings.Contains(lastMsg, "[skip ci]") {
		t.Errorf("remove message = %q", lastMsg)
	}
}
