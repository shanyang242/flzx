package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func digest(b string) string {
	h := sha256.Sum256([]byte(b))
	return hex.EncodeToString(h[:])
}

func fixture(body string) (request, map[string]string, *http.Client) {
	tag := "agent-1.10.0"
	script := fmt.Sprintf("REPO=\"%s\"\nPINNED_VERSION=\"%s\"\nUPDATE_PROTOCOL=\"1\"\nPINNED_SHA256_%s=\"%s\"\n", repository, tag, strings.ToUpper(runtime.GOARCH), digest(body))
	req := request{Command: "AgentUpdate", Action: "upgrade", Tag: tag, Version: "1.9.0", InstallerSHA: digest(script), JobID: strings.Repeat("a", 32)}
	files := map[string]string{"install.sh": script, "flzx-agent-" + runtime.GOARCH: body}
	client := githubReleaseClient()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		key := strings.TrimPrefix(r.URL.String(), "https://github.com/"+repository+"/releases/download/"+tag+"/")
		s, ok := files[key]
		code := http.StatusOK
		if !ok {
			code = http.StatusNotFound
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(s)), Request: r}, nil
	})
	return req, files, client
}

func TestReleaseValidation(t *testing.T) {
	for _, v := range []string{"1.9.0", "1.09.2", "1.9.0-rc", "v2.0.0", "1.9.0/..", "9999999999.0.0", "0.9.0"} {
		if newer(v, "1.9.0") {
			t.Fatalf("accepted %q", v)
		}
	}
	if !newer("1.10.0", "1.9.0") {
		t.Fatal("numeric comparison failed")
	}
	for _, host := range []string{"http://github.com/test", "https://github.com.example.org/", "https://127.0.0.1", "https://user@github.com/"} {
		u, _ := http.NewRequest("GET", host, nil)
		if githubReleaseClient().CheckRedirect(u, nil) == nil {
			t.Fatal("accepted redirect", host)
		}
	}
	for _, bad := range []string{`{"command":"AgentUpdate","script":"bad"}`, `{}{}`} {
		if _, err := decodeRequest([]byte(bad)); err == nil {
			t.Fatal("unexpected fields accepted")
		}
	}
	for _, container := range []bool{false, true} {
		if s, err := Query("", "1.0.0 (linux/amd64)", container, "AgentUpdateStatus", nil); err != nil || s.Supported || s.Version != "1.0.0" || container != (s.Mode == "docker") {
			t.Fatal(s, err)
		}
		if _, err := Query("", "1.0.0", container, "AgentUpdate", nil); err == nil {
			t.Fatal("accepted unmanaged installation")
		}
	}
}

func TestReleasePinsAndSignature(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	prior := signingKey
	t.Cleanup(func() { signingKey = prior })
	signingKey = hex.EncodeToString(pub)
	for _, which := range []string{"valid", "binary", "missing signature", "signature", "digest", "tag", "repository", "protocol", "duplicate digest"} {
		t.Run(which, func(t *testing.T) {
			req, files, client := fixture("new agent")
			script := files["install.sh"]
			switch which {
			case "tag":
				script = strings.Replace(script, req.Tag, "1.10.0", 1)
			case "repository":
				script = strings.Replace(script, repository, "elsewhere/demo", 1)
			case "protocol":
				script = strings.Replace(script, `UPDATE_PROTOCOL="1"`, `UPDATE_PROTOCOL="2"`, 1)
			case "duplicate digest":
				script += script
			}
			req.InstallerSHA = digest(script)
			files["install.sh"] = script
			files["install.sh.sig"] = string(ed25519.Sign(key, []byte(script)))
			switch which {
			case "binary":
				files["flzx-agent-"+runtime.GOARCH] += "!"
			case "missing signature":
				delete(files, "install.sh.sig")
			case "signature":
				files["install.sh.sig"] = strings.Repeat("a", 64)
			case "digest":
				req.InstallerSHA = digest("other")
			}
			path := filepath.Join(t.TempDir(), "candidate")
			err := stageRelease(context.Background(), client, req, path, func() {})
			if (err == nil) != (which == "valid") {
				t.Fatalf("unexpected result %v", err)
			}
			if err == nil {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != "new agent" {
					t.Fatalf("unexpected binary %v", err)
				}
			}
		})
	}
}
