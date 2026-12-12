package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// workspaceSpec describes an API with a workspace lookup (GetMe, as
// mailglo.com names it) and
// operations under /workspaces/{workspaceId}.
const workspaceSpec = `{
  "openapi": "3.0.3",
  "servers": [{"url": "/api/v1"}],
  "paths": {
    "/me": {"get": {"operationId": "GetMe", "summary": "Who am I."}},
    "/workspaces/{workspaceId}/portfolio": {
      "parameters": [{"name": "workspaceId", "in": "path", "required": true, "description": "Workspace identifier."}],
      "get": {"operationId": "getPortfolio", "summary": "Portfolio."}
    },
    "/workspaces/{workspaceId}/cases/{caseId}": {
      "parameters": [
        {"name": "workspaceId", "in": "path", "required": true},
        {"name": "caseId", "in": "path", "required": true}
      ],
      "get": {"operationId": "getCase", "summary": "One case."}
    }
  }
}`

type membership struct{ ID, Name string }

// workspaceServer answers /api/v1/me with the given memberships and every
// other API request with 200.
func workspaceServer(t *testing.T, members ...membership) *fakeServer {
	t.Helper()
	return newFakeServer(t, false, func(f *fakeServer) {
		f.spec = []byte(workspaceSpec)
		f.respond = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path != "/api/v1/me" {
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthenticated"}`))
				return
			}
			list := []map[string]string{}
			for _, m := range members {
				list = append(list, map[string]string{"workspace_id": m.ID, "workspace_name": m.Name, "role": "owner"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"principal_id": "prn_1", "memberships": list})
		}
	})
}

func (f *fakeServer) paths() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p []string
	for _, c := range f.calls {
		p = append(p, c.Path)
	}
	return strings.Join(p, " ")
}

func tokenEnv(t *testing.T, srv *fakeServer) *env {
	e := newEnv(t, srv.URL)
	e.vars["MAILGLO_TOKEN"] = testToken
	return e
}

func TestWorkspaceFromToken(t *testing.T) {
	t.Run("one workspace is used without the flag", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_only", "Acme"})
		want(t, tokenEnv(t, srv).run(t, "get-portfolio"), 0)
		if got := srv.paths(); got != "/api/v1/me /api/v1/workspaces/ws_only/portfolio" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("the same workspace twice counts once", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_only", "Acme"}, membership{"ws_only", "Acme"})
		want(t, tokenEnv(t, srv).run(t, "get-portfolio"), 0)
	})
	t.Run("the flag wins and skips the lookup", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_a", "A"}, membership{"ws_b", "B"})
		want(t, tokenEnv(t, srv).run(t, "get-portfolio", "--workspaceId", "ws_b"), 0)
		if got := srv.paths(); got != "/api/v1/workspaces/ws_b/portfolio" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("several workspaces are listed and nothing else is called", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_a", "Acme"}, membership{"ws_b", "Beta\x1b]52;c;evil\x07"})
		r := tokenEnv(t, srv).run(t, "get-portfolio")
		want(t, r, 2)
		for _, s := range []string{"more than one workspace", "--workspaceId ws_a  Acme", "--workspaceId ws_b  Beta"} {
			if !strings.Contains(r.Stderr, s) {
				t.Errorf("stderr lacks %q: %s", s, r.Stderr)
			}
		}
		if strings.ContainsAny(r.Stderr, "\x1b\x07") {
			t.Errorf("a workspace name reached the terminal unescaped: %q", r.Stderr)
		}
		if got := srv.paths(); got != "/api/v1/me" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("no workspace says how to get one", func(t *testing.T) {
		srv := workspaceServer(t)
		r := tokenEnv(t, srv).run(t, "get-portfolio")
		want(t, r, 1)
		if !strings.Contains(r.Stderr, "isn't in a workspace yet") || strings.Contains(r.Stderr, "--workspaceId") {
			t.Fatalf("stderr: %s", r.Stderr)
		}
	})
	t.Run("a refused token keeps the authentication exit", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_only", "Acme"})
		r := newEnv(t, srv.URL).run(t, "get-portfolio")
		want(t, r, 3)
		if !strings.Contains(r.Stderr, "unauthenticated") {
			t.Fatalf("stderr: %s", r.Stderr)
		}
	})
	t.Run("a usage mistake is reported before any request", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_only", "Acme"})
		e := tokenEnv(t, srv)
		if r := e.run(t, "get-case"); r.Code != 2 || !strings.Contains(r.Stderr, "--caseId") {
			t.Fatalf("missing flag: %+v", r)
		}
		if r := e.run(t, "get-portfolio", "--nope", "x"); r.Code != 2 || !strings.Contains(r.Stderr, "--nope") {
			t.Fatalf("unknown flag: %+v", r)
		}
		if got := srv.paths(); got != "" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("a bad flag value is reported before any request", func(t *testing.T) {
		srv := workspaceServer(t, membership{"ws_only", "Acme"})
		for _, e := range []*env{tokenEnv(t, srv), newEnv(t, srv.URL)} {
			if r := e.run(t, "get-case", "--caseId", "a/b"); r.Code != 2 || !strings.Contains(r.Stderr, "--caseId") {
				t.Fatalf("bad value: %+v", r)
			}
		}
		if got := srv.paths(); got != "" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("an answer without memberships asks for the flag", func(t *testing.T) {
		srv := workspaceServer(t)
		srv.set(func() {
			srv.respond = func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }
		})
		r := tokenEnv(t, srv).run(t, "get-portfolio")
		want(t, r, 1)
		if !strings.Contains(r.Stderr, "Pass --workspaceId") {
			t.Fatalf("stderr: %s", r.Stderr)
		}
	})
	t.Run("an echoed token is hidden", func(t *testing.T) {
		srv := workspaceServer(t)
		srv.set(func() {
			srv.respond = func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"bad ` + r.Header.Get("Authorization") + `"}`))
			}
		})
		for _, args := range [][]string{{"get-portfolio"}, {"get-portfolio", "--workspaceId", "ws_1"}} {
			r := tokenEnv(t, srv).run(t, args...)
			want(t, r, 3)
			if !strings.Contains(r.Stderr, "[MAILGLO_TOKEN]") {
				t.Fatalf("stderr: %s", r.Stderr)
			}
		}
	})
	t.Run("without a lookup in the description the flag stays required", func(t *testing.T) {
		srv := newFakeServer(t, false, func(f *fakeServer) {
			f.spec = []byte(strings.Replace(workspaceSpec, `"GetMe"`, `"GetSelf"`, 1))
		})
		r := tokenEnv(t, srv).run(t, "get-portfolio")
		want(t, r, 2)
		if !strings.Contains(r.Stderr, "missing required --workspaceId") {
			t.Fatalf("stderr: %s", r.Stderr)
		}
	})
}

func TestHelpShowsWorkspaceOptionalAndExitCodes(t *testing.T) {
	srv := workspaceServer(t)
	r := newEnv(t, srv.URL).run(t, "help", "get-portfolio")
	want(t, r, 0)
	info := decode[struct {
		Parameters []struct {
			Flag        string `json:"flag"`
			Required    bool   `json:"required"`
			Description string `json:"description"`
		} `json:"parameters"`
	}](t, r.Stdout)
	if len(info.Parameters) != 1 || info.Parameters[0].Flag != "--workspaceId" || info.Parameters[0].Required ||
		info.Parameters[0].Description != "Workspace identifier. "+workspaceHelp {
		t.Fatalf("help: %+v", info.Parameters)
	}

	r = newEnv(t, srv.URL).run(t, "--help")
	want(t, r, 0)
	for _, s := range []string{"5  conflict or stale state", "6  rate limit or outage", "7  needs a different plan", "--workspaceId is optional"} {
		if !strings.Contains(r.Stdout, s) {
			t.Errorf("--help lacks %q:\n%s", s, r.Stdout)
		}
	}
}
