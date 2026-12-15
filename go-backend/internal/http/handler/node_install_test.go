package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
)

func TestNodeInstallPanelAddress(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "node-install.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "unit-test-secret")
	nodeID := seedRelayTargetNode(t, r, "install-node", "198.51.100.10")

	for _, tc := range []struct {
		name    string
		address string
		missing bool
		valid   bool
	}{
		{name: "missing", missing: true},
		{name: "empty"},
		{name: "whitespace", address: " \t\n "},
		{name: "path-only", address: "/api/v1"},
		{name: "backend-url", address: " https://panel.example.com:6365/api/v1/ ", valid: true},
		{name: "explicit-http", address: "http://panel.example.com:6365/api/v1/", valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.missing {
				if err := r.UpsertConfig("ip", tc.address, 0); err != nil {
					t.Fatal(err)
				}
			}
			for _, mode := range []string{"script", "docker", "docker-compose", "all"} {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install",
					strings.NewReader(fmt.Sprintf(`{"id":%d,"mode":%q}`, nodeID, mode)))
				rec := httptest.NewRecorder()
				h.nodeInstall(rec, req)
				var out response.R
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if !tc.valid {
					if out.Code != -1 || !strings.Contains(out.Msg, "面板后端地址") || out.Data != nil {
						t.Fatalf("%s generated command with no address: %+v", mode, out)
					}
					continue
				}
				if out.Code != 0 || !strings.Contains(rec.Body.String(), "panel.example.com:6365") {
					t.Fatalf("%s: %s", mode, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "https://panel.example.com:6365/api/v1/") {
					t.Fatalf("%s did not normalize backend URL: %s", mode, rec.Body.String())
				}
				wantScheme := "https://"
				if strings.HasPrefix(tc.address, "http://") {
					wantScheme = "http://"
				}
				if !strings.Contains(rec.Body.String(), wantScheme+"panel.example.com:6365") {
					t.Fatalf("%s lost transport scheme: %s", mode, rec.Body.String())
				}
			}
		})
	}
}

// Execute the generated command with an isolated Docker stub: exercise shell
// quoting, existing mount preservation, and the order of destructive operations.
func TestDockerInstallCommand(t *testing.T) {
	old := githubRepo
	githubRepo = "shanyang242/flzx"
	defer func() { githubRepo = old }()
	for _, tc := range []struct {
		name, existing, mount, pullFailure, wantName, wantMount, wantImage string
		fail                                                               bool
	}{
		{name: "fresh", wantName: "flzx-agent", wantMount: "/etc/flzx-agent:/etc/flzx-agent", wantImage: "flzx-agent"},
		{name: "repeat", existing: "flzx-agent", mount: "agent-volume", wantName: "flzx-agent", wantMount: "agent-volume:/etc/flzx-agent", wantImage: "flzx-agent"},
		{name: "missing-mount", existing: "flzx-agent", fail: true},
		{name: "multiple-mounts", existing: "flzx-agent", mount: "one\ntwo", fail: true},
		{name: "pull-failure", existing: "flzx-agent", mount: "keep-me", pullFailure: "all", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls.jsonl")
			fake := `#!/usr/bin/env python3
import json,os,sys
args=sys.argv[1:]
with open(os.environ["FLZX_TEST_LOG"],"a") as f:f.write(json.dumps(args)+"\n")
existing=dict((x.split("=")+["ghcr.io/shanyang242/flzx-agent:3.4.0"])[:2] for x in os.environ["FLZX_TEST_EXISTING"].split(",") if x)
if args[0]=="inspect":
 if args[2]=="{{.Name}}" or args[2]=="{{.Config.Image}}":
  if args[-1] not in existing:sys.exit(1)
  print("/"+args[-1] if args[2]=="{{.Name}}" else existing[args[-1]])
 else:print(os.environ["FLZX_TEST_MOUNT"])
elif args[0]=="pull":
 failure=os.environ["FLZX_TEST_PULL_FAILURE"]
 if failure=="all":sys.exit(1)
`
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FLZX_TEST_LOG", log)
			t.Setenv("FLZX_TEST_EXISTING", tc.existing)
			t.Setenv("FLZX_TEST_MOUNT", tc.mount)
			t.Setenv("FLZX_TEST_PULL_FAILURE", tc.pullFailure)
			secret := "secret with '$() and spaces"
			out, err := exec.Command("sh", "-c", dockerInstallCommand("3.4.0", "panel.example.com:6365", secret, false)).CombinedOutput()
			if (err != nil) != tc.fail {
				t.Fatalf("error=%v output=%s", err, out)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var run []string
			pulled := false
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var args []string
				if err := json.Unmarshal([]byte(line), &args); err != nil {
					t.Fatal(err)
				}
				if args[0] == "pull" {
					pulled = true
				}
				if args[0] == "rm" || args[0] == "run" {
					if tc.fail {
						t.Fatalf("mutated Docker after failed preflight: %v", args)
					}
					if !pulled {
						t.Fatal("changed container before pulling the image")
					}
				}
				if args[0] == "run" {
					run = args
				}
			}
			if tc.fail {
				return
			}
			for _, want := range []string{tc.wantName, tc.wantMount, "FLZX_AGENT_SECRET=" + secret, "ghcr.io/shanyang242/" + tc.wantImage + ":3.4.0"} {
				if !slices.Contains(run, want) {
					t.Fatalf("missing argument %q in %q", want, run)
				}
			}
		})
	}
}

func TestDockerInstallCommandPrivileged(t *testing.T) {
	plain := dockerInstallCommand("3.4.0", "panel.example.com:6365", "s3cret", false)
	if strings.Contains(plain, "--privileged") {
		t.Errorf("unexpected --privileged in %s", plain)
	}

	privileged := dockerInstallCommand("3.4.0", "panel.example.com:6365", "s3cret", true)
	want := strings.Replace(plain, "--cap-add NET_ADMIN", "--cap-add NET_ADMIN --privileged", 1)
	if privileged != want {
		t.Fatalf("privileged command changed unexpected arguments:\n got: %s\nwant: %s", privileged, want)
	}
}

func TestDockerComposeInstallCommand(t *testing.T) {
	old := githubRepo
	githubRepo = "shanyang242/flzx"
	defer func() { githubRepo = old }()

	cmd := dockerComposeInstallCommand("3.4.0", "panel.example.com:6365", "s3cret", false)
	for _, want := range []string{
		"mkdir -p /opt/docker/flzx-agent",
		"(umask 077 && cat > /opt/docker/flzx-agent/docker-compose.yaml) <<'EOF'",
		"/opt/docker/flzx-agent/docker-compose.yaml",
		"image: ghcr.io/shanyang242/flzx-agent:3.4.0",
		"container_name: flzx-agent",
		"restart: unless-stopped",
		"network_mode: host",
		"      - NET_ADMIN",
		"      - /etc/flzx-agent:/etc/flzx-agent",
		`FLZX_AGENT_DATA_DIR: "/etc/flzx-agent"`,
		`FLZX_AGENT_ADDR: "panel.example.com:6365"`,
		`FLZX_AGENT_SECRET: "s3cret"`,
		"chmod 600 /opt/docker/flzx-agent/docker-compose.yaml",
		"if docker container inspect flzx-agent >/dev/null 2>&1; then",
		"docker rm -f flzx-agent >/dev/null",
		"docker compose -f /opt/docker/flzx-agent/docker-compose.yaml up -d",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in %s", want, cmd)
		}
	}
	if strings.Contains(cmd, "privileged: true") {
		t.Errorf("unexpected privileged mode in %s", cmd)
	}

	privileged := dockerComposeInstallCommand("3.4.0", "panel.example.com:6365", "s3cret", true)
	if !strings.Contains(privileged, "    privileged: true") {
		t.Errorf("missing privileged mode in %s", privileged)
	}
}

// The heredoc must be a Compose file that delivers the panel address and
// secret unchanged, even with characters Compose or YAML treat specially.
func TestDockerComposeInstallFileParses(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	const secret = `a$b${HOME}"c'\\d`
	const addr = "panel.example.com:6365"
	cmd := dockerComposeInstallCommand("3.4.0", addr, secret, true)
	start := strings.Index(cmd, "<<'EOF'\n")
	end := strings.Index(cmd, "\nEOF\n")
	if start < 0 || end < start {
		t.Fatalf("no compose heredoc in %s", cmd)
	}
	path := filepath.Join(t.TempDir(), "docker-compose.yaml")
	if err := os.WriteFile(path, []byte(cmd[start+len("<<'EOF'\n"):end+1]), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "compose", "-f", path, "config", "--format", "json").CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose config: %v\n%s", err, out)
	}
	var cfg struct {
		Services map[string]struct {
			Privileged  bool              `json:"privileged"`
			Environment map[string]string `json:"environment"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	svc := cfg.Services["flzx-agent"]
	if !svc.Privileged {
		t.Error("privileged switch lost")
	}
	for key, want := range map[string]string{
		"FLZX_AGENT_SECRET": secret,
		"FLZX_AGENT_ADDR":   addr,
	} {
		// `config` escapes "$" again so its output reads back the same; an
		// unescaped "$" would have been interpolated away instead.
		if got := strings.ReplaceAll(svc.Environment[key], "$$", "$"); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestLegacyPanelGithubMirrorFallsBackForInstallAndRealm(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "legacy-mirror-fallback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "unit-test-secret")
	nodeID := seedRelayTargetNode(t, r, "legacy-mirror-node", "198.51.100.11")

	if err := r.UpsertConfig("ip", "panel.example.com:6365", 0); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertConfig("github_proxy_enabled", "true", 0); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertConfig("github_proxy_url", "https://panel.example.com:6365/api/v1/open_api/gh", 0); err != nil {
		t.Fatal(err)
	}

	enabled, proxyURL := h.getGithubProxyConfig()
	if !enabled || proxyURL != defaultGithubProxyURL {
		t.Fatalf("getGithubProxyConfig() = (%v, %q), want (true, %q)", enabled, proxyURL, defaultGithubProxyURL)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install",
		strings.NewReader(fmt.Sprintf(`{"id":%d,"mode":"script"}`, nodeID)))
	rec := httptest.NewRecorder()
	h.nodeInstall(rec, req)
	var out response.R
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	cmd, _ := out.Data.(string)
	if out.Code != 0 || strings.Contains(cmd, "/api/v1/open_api/gh") || !strings.Contains(cmd, defaultGithubProxyURL) {
		t.Fatalf("nodeInstall did not fall back from legacy mirror: code=%d cmd=%q", out.Code, cmd)
	}

	k, err := h.ensureRealmKernel(nodeID, true)
	if err != nil || k == nil {
		t.Fatalf("ensureRealmKernel: %+v %v", k, err)
	}
	payload, _, err := h.buildKernelApplyPayload(k)
	if err != nil {
		t.Fatal(err)
	}
	dl, ok := payload["download"].(map[string]interface{})
	if !ok {
		t.Fatalf("unexpected download payload type %T", payload["download"])
	}
	dlURL, _ := dl["url"].(string)
	if strings.Contains(dlURL, "/api/v1/open_api/gh") || !strings.HasPrefix(dlURL, defaultGithubProxyURL+"/") {
		t.Fatalf("realm download URL did not fall back from legacy mirror: %+v", dl)
	}
}

func TestDefaultNodeInstallScriptAndReleasePackaging(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))
	scriptBytes, err := os.ReadFile(filepath.Join(repoRoot, "install.sh"))
	if err != nil {
		t.Fatalf("read repo install.sh: %v", err)
	}
	script := string(scriptBytes)
	for _, want := range []string{
		`REPO="`,
		`PINNED_VERSION=""`,
		`PINNED_SHA256_AMD64=""`,
		`PINNED_SHA256_ARM64=""`,
		`verify_agent_binary`,
		`CHECKSUM_URL="${direct_url}.sha256"`,
		`PROXY_ENABLED`,
		`PROXY_URL`,
		`getopts "a:s:"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("install.sh missing expected marker %q", want)
		}
	}
	if strings.Contains(script, `CHECKSUM_URL="${DOWNLOAD_URL}.sha256"`) {
		t.Fatal("install.sh must not default CHECKSUM_URL to proxied DOWNLOAD_URL")
	}

	workflowBytes, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "docker-build.yml"))
	if err != nil {
		t.Fatalf("read docker-build.yml: %v", err)
	}
	workflow := string(workflowBytes)
	for _, want := range []string{
		`cp install.sh ./artifacts/install.sh`,
		`PINNED_SHA256_AMD64=`,
		`PINNED_SHA256_ARM64=`,
		`sha256sum install.sh > install.sh.sha256`,
		`./artifacts/install.sh`,
		`gh release upload "${VERSION}" ./artifacts/install.sh --clobber`,
		`gh release upload "${VERSION}" ./artifacts/install.sh.sha256 --clobber`,
	} {
		if !strings.Contains(workflow, want) {
			t.Fatalf("docker-build.yml missing release packaging step %q", want)
		}
	}
}
