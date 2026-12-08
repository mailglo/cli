package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// workspaceParam is the path parameter that picks the workspace, and meID
// the operation that lists the workspaces a token can open, matched without
// regard to case (mailglo.com names it GetMe).
const (
	workspaceParam = "workspaceId"
	meID           = "getMe"
	workspaceHelp  = "Optional when your token can open only one workspace."
	// maxMeBytes caps the response read from the workspace lookup.
	maxMeBytes = 8 << 20
)

// me returns the operation that lists the token's workspaces, or nil when
// the server's description has none the CLI can call without flags.
func (a *api) me() *operation {
	for _, o := range a.Ops {
		if !strings.EqualFold(o.ID, meID) || o.Method != http.MethodGet || o.Unsupported != "" || o.Body != nil {
			continue
		}
		for _, p := range o.Params {
			if p.Required {
				return nil
			}
		}
		return o
	}
	return nil
}

// workspaceIndex is the index of o's required workspace path parameter
// that the CLI can fill in, or -1.
func workspaceIndex(o *operation, me *operation) int {
	if me == nil || o == me {
		return -1
	}
	if i, ok := o.byLoc[[2]string{"path", workspaceParam}]; ok && o.Params[i].Required && !o.Params[i].Array {
		return i
	}
	return -1
}

// findWorkspace asks the server which workspaces the token can open and
// returns the only one, or an exit code after saying what to do instead.
func findWorkspace(base *url.URL, docURL string, me *operation, token string, stderr io.Writer) (string, int) {
	target, headers, err := buildRequest(me, apiBase(base, docURL, me), nil)
	if err != nil {
		return "", fail(stderr, exitError, err.Error())
	}
	if u, err := url.Parse(target); err != nil || u.User != nil || !sameOrigin(u, base) {
		return "", fail(stderr, exitError, "refusing a request outside "+origin(base)+": "+target)
	}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", fail(stderr, exitError, err.Error())
	}
	req.Header = headers
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: sameOriginRedirects, Transport: transport(base)}
	resp, err := client.Do(req)
	if err != nil {
		return "", fail(stderr, exitRetry, "request failed: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxMeBytes+1))
	if err != nil {
		return "", fail(stderr, exitRetry, "reading the response failed: "+err.Error())
	}
	if resp.StatusCode >= 400 {
		if len(bytes.TrimSpace(out)) == 0 {
			out = []byte(fmt.Sprintf(`{"status":%d}`, resp.StatusCode))
		}
		_ = write(stderr, stderr, append(printable(out, token), '\n'))
		return "", exitCode(resp.StatusCode)
	}
	if resp.StatusCode >= 300 || len(out) > maxMeBytes {
		return "", fail(stderr, exitError, "Couldn't read which workspaces this token can open. Pass --workspaceId.")
	}
	var body struct {
		Memberships *[]struct {
			ID   string `json:"workspace_id"`
			Name string `json:"workspace_name"`
		} `json:"memberships"`
	}
	if err := json.Unmarshal(out, &body); err != nil || body.Memberships == nil {
		return "", fail(stderr, exitError, "Couldn't read which workspaces this token can open. Pass --workspaceId.")
	}
	var ids []string
	names := map[string]string{}
	for _, m := range *body.Memberships {
		if m.ID == "" {
			continue
		}
		if _, seen := names[m.ID]; !seen {
			ids = append(ids, m.ID)
		}
		names[m.ID] = m.Name
	}
	switch len(ids) {
	case 1:
		return ids[0], exitOK
	case 0:
		return "", fail(stderr, exitError, "This token isn't in a workspace yet. Create one in MailGlo, or ask a workspace owner to add you.")
	}
	var b strings.Builder
	b.WriteString("mailglo: This token can open more than one workspace. Pick one with --workspaceId:\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "  --workspaceId %s  %s\n", cleanText(id), cleanText(names[id]))
	}
	_ = write(stderr, stderr, []byte(b.String()))
	return "", exitUsage
}
