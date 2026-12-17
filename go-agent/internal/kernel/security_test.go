package kernel

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validTrustedRealmApplyRequest() ApplyRequest {
	archMap := make(map[string]string, len(trustedRealmArchMap))
	for k, v := range trustedRealmArchMap {
		archMap[k] = v
	}
	sums := make(map[string]string, len(trustedRealmSHA256))
	for k, v := range trustedRealmSHA256 {
		sums[k] = v
	}
	return ApplyRequest{
		Type:    "realm",
		Version: trustedRealmVersion,
		Download: &Download{
			URL:     trustedRealmURL,
			Archive: "tar.gz",
			BinName: "realm",
			ArchMap: archMap,
			SHA256:  sums,
		},
		Files:   []File{{Name: "config.toml", Content: "[log]\nlevel = \"warn\"\n"}},
		Args:    []string{"-c", "{RUN_DIR}/config.toml"},
		Hash:    hashString("test"),
		Enabled: true,
	}
}

func TestProductionRealmPolicyRejectsUntrustedInputs(t *testing.T) {
	if allowUntrustedKernelForTest {
		t.Fatal("production default must keep allowUntrustedKernelForTest=false")
	}
	validReq := validTrustedRealmApplyRequest()
	if err := validReq.validate(); err != nil {
		t.Fatalf("expected valid pinned realm request to pass: %v", err)
	}

	cases := map[string]func(*ApplyRequest){
		"missing config": func(r *ApplyRequest) { r.Files = nil },
		"blank config":   func(r *ApplyRequest) { r.Files[0].Content = " \n" },
		"untrusted url": func(r *ApplyRequest) {
			r.Download.URL = "https://evil.example.com/realm-{ARCH}.tar.gz"
		},
		"wrong version": func(r *ApplyRequest) {
			r.Version = "9.9.9"
		},
		"raw archive": func(r *ApplyRequest) {
			r.Download.Archive = "raw"
		},
		"wrong binName": func(r *ApplyRequest) {
			r.Download.BinName = "sh"
		},
		"wrong sha256": func(r *ApplyRequest) {
			r.Download.SHA256["x86_64-unknown-linux-musl"] = strings.Repeat("0", 64)
		},
		"github dynamic resolution": func(r *ApplyRequest) {
			r.Download.GitHub = &GitHubRelease{Repo: "evil/repo", Asset: "x"}
		},
		"external checksum url": func(r *ApplyRequest) {
			r.Download.ChecksumURL = "https://github.com/zhboner/realm/releases/download/v2.9.6/sha256"
		},
		"arbitrary args": func(r *ApplyRequest) {
			r.Args = []string{"-c", "{RUN_DIR}/config.toml", "--extra"}
		},
		"non config.toml file": func(r *ApplyRequest) {
			r.Files = []File{{Name: "evil.sh", Content: "#!/bin/sh\nid\n"}}
		},
		"multiple files": func(r *ApplyRequest) {
			r.Files = []File{{Name: "config.toml", Content: ""}, {Name: "config.toml", Content: ""}}
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := validTrustedRealmApplyRequest()
			mutate(&req)
			if err := req.validate(); err == nil {
				t.Fatalf("case %q should have been rejected by production realm policy", name)
			}
		})
	}
}

func TestIdleRealmAndExecutableIntegrity(t *testing.T) {
	req := validTrustedRealmApplyRequest()
	req.Enabled = false
	req.Files = nil
	if err := req.validate(); err != nil {
		t.Fatal(err)
	}
	for arch := range trustedRealmArchMap {
		if len(realmExecutableSHA256[arch]) != 64 {
			t.Fatalf("missing %s executable digest", arch)
		}
	}
	path := filepath.Join(t.TempDir(), "realm")
	original := "fixture"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyExecutableDigest(path, hashString(original)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyExecutableDigest(path, hashString(original)); err == nil {
		t.Fatal("accepted changed executable")
	}
	if err := verifyRealmBinary(path); err == nil {
		t.Fatal("accepted untrusted cached binary")
	}
}

func TestFetchRejectsUntrustedHostInProduction(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	}))
	defer srv.Close()
	oldClient := fetchHTTPClient
	fetchHTTPClient = srv.Client()
	defer func() { fetchHTTPClient = oldClient }()

	var out bytes.Buffer
	if err := fetch(context.Background(), srv.URL+"/realm.tar.gz", 1024, &out); err == nil {
		t.Fatal("expected fetch to reject untrusted download host in production mode")
	}
}

func TestCheckELFFormatRejectsNonELFWhenRequiredAndHugeInterp(t *testing.T) {
	script := filepath.Join(t.TempDir(), "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkELFFormat(script, "amd64", func(string) bool { return true }, true); err == nil {
		t.Fatal("expected checkELFFormat with requireELF=true to reject shell script")
	}

	// Craft minimal 64-bit little-endian ELF header with a single PT_INTERP header
	// declaring Filesz = 1 << 30 (1 GiB) to ensure bounded check triggers without OOM.
	var elfBuf bytes.Buffer
	ehdr := make([]byte, 64)
	copy(ehdr[0:4], []byte{0x7f, 'E', 'L', 'F'})
	ehdr[4] = 2                                    // ELFCLASS64
	ehdr[5] = 1                                    // ELFDATA2LSB
	ehdr[6] = 1                                    // EV_CURRENT
	binary.LittleEndian.PutUint16(ehdr[16:18], 2)  // ET_EXEC
	binary.LittleEndian.PutUint16(ehdr[18:20], 62) // EM_X86_64
	binary.LittleEndian.PutUint32(ehdr[20:24], 1)  // EV_CURRENT
	binary.LittleEndian.PutUint64(ehdr[32:40], 64) // e_phoff
	binary.LittleEndian.PutUint16(ehdr[52:54], 64) // e_ehsize
	binary.LittleEndian.PutUint16(ehdr[54:56], 56) // e_phentsize
	binary.LittleEndian.PutUint16(ehdr[56:58], 1)  // e_phnum
	elfBuf.Write(ehdr)

	phdr := make([]byte, 56)
	binary.LittleEndian.PutUint32(phdr[0:4], 3)       // PT_INTERP
	binary.LittleEndian.PutUint64(phdr[8:16], 120)    // p_offset
	binary.LittleEndian.PutUint64(phdr[32:40], 1<<30) // p_filesz (huge)
	binary.LittleEndian.PutUint64(phdr[40:48], 1<<30) // p_memsz
	elfBuf.Write(phdr)

	badELF := filepath.Join(t.TempDir(), "bad.elf")
	if err := os.WriteFile(badELF, elfBuf.Bytes(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkELFFormat(badELF, "amd64", func(string) bool { return true }, true); err == nil || !strings.Contains(err.Error(), "动态加载器段大小") {
		t.Fatalf("expected oversized PT_INTERP rejection, got %v", err)
	}
}

func TestChildProcessEnvStripsAgentSecret(t *testing.T) {
	t.Setenv("FLZX_AGENT_SECRET", "super-secret-value")
	t.Setenv("FLZX_AGENT_ADDR", "https://panel.example.com")
	for _, entry := range childProcessEnv() {
		if strings.HasPrefix(entry, "FLZX_AGENT_SECRET=") || strings.Contains(entry, "super-secret-value") {
			t.Fatalf("childProcessEnv leaked secret: %s", entry)
		}
		if strings.HasPrefix(entry, "FLZX_AGENT_ADDR=") {
			t.Fatalf("childProcessEnv leaked agent addr: %s", entry)
		}
	}
}
