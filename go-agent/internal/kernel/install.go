package kernel

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	maxDownloadBytes     = 256 << 20
	maxEntryBytes        = 256 << 20
	maxTotalExtractBytes = 256 << 20
	maxExtractEntries    = 64
	downloadTimeout      = 4 * time.Minute
)

var sha256HexPattern = regexp.MustCompile(`\b[0-9a-fA-F]{64}\b`)

// Hashes of the unpacked executables, taken from the verified 2.9.6 archives.
// These also cover preinstalled files in Docker volumes and script installs.
var realmExecutableSHA256 = map[string]string{
	"amd64": "6a1733bfc51e3d19743757ca08f4c81f36afe7972eab0607bef264fc99064208",
	"arm64": "386f1f3845d3ccf07541b00fcf7e9ba51209666134265ef49cf63dc1896e7326",
	"arm":   "ac3772583d6f0cd86576960e87e06b652d3a645ce0da70f451318391988f8cfd",
}

func verifyRealmBinary(path string) error {
	if allowUntrustedKernelForTest {
		return nil
	}
	return verifyExecutableDigest(path, realmExecutableSHA256[runtime.GOARCH])
}

func verifyExecutableDigest(path, want string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if want == "" || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxEntryBytes {
		return fmt.Errorf("realm 二进制文件或架构无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxEntryBytes+1))
	if err != nil {
		return err
	}
	if n != info.Size() || hex.EncodeToString(h.Sum(nil)) != want {
		return fmt.Errorf("realm 二进制文件 SHA256 校验失败")
	}
	return nil
}

// parseChecksum extracts the first SHA-256 digest from a checksum file. It
// accepts `sha256sum` output as well as digest files where the 64-hex token
// is the only one of that length (MD5/SHA1/SHA512 differ).
func parseChecksum(body string) (string, bool) {
	for _, line := range strings.Split(body, "\n") {
		upper := strings.ToUpper(line)
		if strings.Contains(upper, "SHA2-512") || strings.Contains(upper, "SHA512") {
			continue
		}
		if m := sha256HexPattern.FindString(line); m != "" {
			return strings.ToLower(m), true
		}
	}
	return "", false
}

func resolveArch(d *Download) (string, error) {
	if len(d.ArchMap) == 0 {
		return runtime.GOARCH, nil
	}
	if v, ok := d.ArchMap[runtime.GOARCH]; ok && v != "" {
		return v, nil
	}
	return "", fmt.Errorf("内核不支持当前架构 %s", runtime.GOARCH)
}

// fetchHTTPClient allows tests to supply a TLS test server's client.
var fetchHTTPClient = http.DefaultClient

func isTrustedDownloadHost(host string) bool {
	_, ok := trustedDownloadHosts[strings.ToLower(strings.TrimSpace(host))]
	return ok
}

func fetch(ctx context.Context, rawURL string, limit int64, w io.Writer) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return fmt.Errorf("下载地址仅支持 HTTPS: %s", rawURL)
	}
	if !allowUntrustedKernelForTest && !isTrustedDownloadHost(parsed.Hostname()) {
		return fmt.Errorf("拒绝从不受信任的主机下载: %s", parsed.Hostname())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return err
	}
	client := *fetchHTTPClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("重定向次数过多")
		}
		if req.URL == nil || !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("拒绝降级到非 HTTPS 重定向地址")
		}
		if !allowUntrustedKernelForTest && !isTrustedDownloadHost(req.URL.Hostname()) {
			return fmt.Errorf("拒绝重定向到不受信任的主机: %s", req.URL.Hostname())
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败: HTTP %d (%s)", resp.StatusCode, parsed.String())
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("下载中断: %v", err)
	}
	if n > limit {
		return fmt.Errorf("下载文件过大")
	}
	return nil
}

// githubAPIBase is a variable so tests can point it at a local server.
var githubAPIBase = "https://api.github.com"

type githubReleaseJSON struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		Digest             string `json:"digest"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// resolveGitHub fills in the download URL and digest of a release asset from
// the GitHub API (the asset "digest" field is "sha256:<hex>").
func resolveGitHub(ctx context.Context, g *GitHubRelease, arch string) (url, digest string, err error) {
	path := "latest"
	if g.Tag != "" {
		path = "tags/" + g.Tag
	}
	apiURL := fmt.Sprintf("%s/repos/%s/releases/%s", githubAPIBase, g.Repo, path)
	var body strings.Builder
	if err := fetch(ctx, apiURL, 4<<20, &body); err != nil {
		return "", "", fmt.Errorf("查询 GitHub 发布信息失败: %v", err)
	}
	var rel githubReleaseJSON
	if err := json.Unmarshal([]byte(body.String()), &rel); err != nil {
		return "", "", fmt.Errorf("解析 GitHub 发布信息失败: %v", err)
	}
	version := strings.TrimPrefix(rel.TagName, "v")
	name := strings.NewReplacer("{VERSION}", version, "{ARCH}", arch).Replace(g.Asset)
	for _, a := range rel.Assets {
		if a.Name != name {
			continue
		}
		digest = strings.ToLower(strings.TrimPrefix(a.Digest, "sha256:"))
		if !sha256HexPattern.MatchString(digest) || len(digest) != 64 {
			return "", "", fmt.Errorf("GitHub 未提供 %s 的校验值", name)
		}
		return a.BrowserDownloadURL, digest, nil
	}
	return "", "", fmt.Errorf("发布 %s 中没有文件 %s", rel.TagName, name)
}

// install downloads, verifies and unpacks a binary into binDir. It refuses to
// install anything whose SHA-256 it cannot establish.
func install(d *Download, binDir string) error {
	if !allowUntrustedKernelForTest {
		if err := d.validateTrustedRealm(); err != nil {
			return err
		}
	}
	arch, err := resolveArch(d)
	if err != nil {
		return err
	}
	downloadURL := strings.ReplaceAll(d.URL, "{ARCH}", arch)
	sumURL := strings.ReplaceAll(d.ChecksumURL, "{ARCH}", arch)
	want := strings.ToLower(d.SHA256[arch])
	if !allowUntrustedKernelForTest {
		pinned, ok := trustedRealmSHA256[arch]
		if !ok {
			return fmt.Errorf("当前架构 %s 没有内置受信任的 realm 校验值", arch)
		}
		if !strings.HasPrefix(downloadURL, trustedRealmURLPrefix) {
			return fmt.Errorf("非法的 realm 下载地址")
		}
		want = pinned
		sumURL = ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()

	if allowUntrustedKernelForTest && d.GitHub != nil && (strings.Contains(downloadURL, "{VERSION}") || downloadURL == "" || (want == "" && sumURL == "")) {
		ghURL, digest, err := resolveGitHub(ctx, d.GitHub, arch)
		if err != nil {
			return err
		}
		downloadURL, want = ghURL, digest
	}
	if strings.Contains(downloadURL, "{VERSION}") || downloadURL == "" {
		return fmt.Errorf("下载地址不完整")
	}
	if want == "" && sumURL == "" {
		return fmt.Errorf("没有可用的 SHA256 校验值，拒绝安装")
	}

	if err := os.MkdirAll(filepath.Dir(binDir), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(binDir), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	hasher := sha256.New()
	if err := fetch(ctx, downloadURL, maxDownloadBytes, io.MultiWriter(tmp, hasher)); err != nil {
		return err
	}
	if want == "" {
		var sb strings.Builder
		if err := fetch(ctx, sumURL, 64<<10, &sb); err != nil {
			return fmt.Errorf("获取校验文件失败: %v", err)
		}
		var ok bool
		if want, ok = parseChecksum(sb.String()); !ok {
			return fmt.Errorf("校验文件中没有 SHA256")
		}
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); got != want {
		return fmt.Errorf("SHA256 校验失败: %s != %s", got, want)
	}

	staging := binDir + ".staging"
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(staging)

	onlyName := ""
	if !allowUntrustedKernelForTest {
		onlyName = d.BinName
	}
	switch d.Archive {
	case "zip":
		err = extractZip(tmp.Name(), staging, onlyName)
	case "tar.gz":
		err = extractTarGz(tmp.Name(), staging, onlyName)
	default:
		err = copyFile(tmp.Name(), filepath.Join(staging, d.BinName), 0o755)
	}
	if err != nil {
		return err
	}
	bin := filepath.Join(staging, d.BinName)
	if st, err := os.Stat(bin); err != nil || st.IsDir() {
		return fmt.Errorf("压缩包中没有找到 %s", d.BinName)
	}
	if err := verifyRealmBinary(bin); err != nil {
		return err
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(binDir)
	return os.Rename(staging, binDir)
}

// entryName flattens archive paths ("realm-2.9.6/realm") to
// their base name and rejects anything unsafe.
func entryName(name string) (string, bool) {
	base := filepath.Base(filepath.Clean("/" + name))
	if base == "/" || base == "." || !safeName(base) {
		return "", false
	}
	return base, true
}

func extractZip(src, dst, onlyName string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("解压失败: %v", err)
	}
	defer zr.Close()
	var totalBytes int64
	entries := 0
	for _, f := range zr.File {
		if !f.Mode().IsRegular() {
			continue
		}
		name, ok := entryName(f.Name)
		if !ok {
			continue
		}
		if onlyName != "" && name != onlyName {
			continue
		}
		entries++
		if entries > maxExtractEntries {
			return fmt.Errorf("压缩包内文件数量过多")
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		remaining := maxTotalExtractBytes - totalBytes
		if remaining <= 0 {
			rc.Close()
			return fmt.Errorf("压缩包解压总大小超限")
		}
		written, err := writeLimitedCount(filepath.Join(dst, name), rc, f.Mode().Perm()|0o600, minInt64(maxEntryBytes, remaining))
		rc.Close()
		if err != nil {
			return err
		}
		totalBytes += written
	}
	return nil
}

func extractTarGz(src, dst, onlyName string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压失败: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var totalBytes int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("解压失败: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name, ok := entryName(hdr.Name)
		if !ok {
			continue
		}
		if onlyName != "" && name != onlyName {
			continue
		}
		entries++
		if entries > maxExtractEntries {
			return fmt.Errorf("压缩包内文件数量过多")
		}
		remaining := maxTotalExtractBytes - totalBytes
		if remaining <= 0 {
			return fmt.Errorf("压缩包解压总大小超限")
		}
		written, err := writeLimitedCount(filepath.Join(dst, name), tr, os.FileMode(hdr.Mode).Perm()|0o600, minInt64(maxEntryBytes, remaining))
		if err != nil {
			return err
		}
		totalBytes += written
	}
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func writeLimited(path string, r io.Reader, mode os.FileMode) error {
	_, err := writeLimitedCount(path, r, mode, maxEntryBytes)
	return err
}

func writeLimitedCount(path string, r io.Reader, mode os.FileMode, limit int64) (int64, error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(r, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = fmt.Errorf("压缩包内文件过大")
	}
	return n, err
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeLimited(dst, in, mode)
}

// writeFileAtomic replaces path without leaving a half-written config behind.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	return replaceFile(path, data, mode, false)
}

// The meter must durably publish its journal before asking nft to replace
// the table. Sync the file contents and, on Linux, the rename itself.
func replaceFile(path string, data []byte, mode os.FileMode, durable bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if durable && runtime.GOOS == "linux" {
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	return nil
}
