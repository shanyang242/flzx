package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Release builds pin their own repository. Neither the panel nor an update
// request can change the origin or the signing policy of an installed node.
var repository = "shanyang242/flzx"
var signingKey string

const maxBinary = 96 << 20

func githubReleaseClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			host := req.URL.Host
			if len(via) > 4 || req.URL.Scheme != "https" || req.URL.User != nil ||
				(host != "release-assets.githubusercontent.com" && host != "objects.githubusercontent.com" && host != "github.com") {
				return errors.New("拒绝非 GitHub 发布地址")
			}
			return nil
		},
	}
}

func fetch(ctx context.Context, client *http.Client, url string, out io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.New("发布地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("连接 GitHub 发布服务失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("发布文件下载失败（HTTP %d）", resp.StatusCode)
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, limit+1))
	if err != nil || n == 0 || n > limit {
		return errors.New("下载未完成或文件大小异常")
	}
	return nil
}

// Read the release installer as data only. Bind the binary to this exact
// installer, release tag and architecture, never run the downloaded script.
func pinnedBinary(script, tag, arch string) (string, error) {
	if (arch != "amd64" && arch != "arm64") || !versionPattern.MatchString(strings.TrimPrefix(tag, "agent-")) {
		return "", errors.New("不支持此版本或架构")
	}
	for _, line := range []string{`REPO="` + repository + `"`, `PINNED_VERSION="` + tag + `"`, `UPDATE_PROTOCOL="1"`} {
		if !strings.Contains("\n"+script+"\n", "\n"+line+"\n") {
			return "", errors.New("目标版本不兼容在线升级，请手动更新")
		}
	}
	re := regexp.MustCompile(`(?m)^PINNED_SHA256_` + strings.ToUpper(arch) + `="([a-f0-9]{64})"$`)
	matches := re.FindAllStringSubmatch(script, 2)
	if len(matches) != 1 {
		return "", errors.New("发布文件缺少有效的 Agent 校验值")
	}
	return matches[0][1], nil
}

func stageRelease(ctx context.Context, client *http.Client, req request, path string, verifying func()) error {
	base := "https://github.com/" + repository + "/releases/download/" + req.Tag + "/"
	var script strings.Builder
	if err := fetch(ctx, client, base+"install.sh", &script, 1<<20); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(script.String()))
	if hex.EncodeToString(sum[:]) != req.InstallerSHA {
		return errors.New("安装脚本与主控固定的 SHA256 不符")
	}
	if signingKey != "" {
		key, err := hex.DecodeString(signingKey)
		var sig strings.Builder
		if err != nil || len(key) != ed25519.PublicKeySize || fetch(ctx, client, base+"install.sh.sig", &sig, ed25519.SignatureSize) != nil ||
			!ed25519.Verify(key, []byte(script.String()), []byte(sig.String())) {
			return errors.New("发布签名验证失败")
		}
	}
	digest, err := pinnedBinary(script.String(), req.Tag, runtime.GOARCH)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("无法创建升级文件")
	}
	defer file.Close()
	h := sha256.New()
	if err := fetch(ctx, client, base+"flzx-agent-"+runtime.GOARCH, io.MultiWriter(file, h), maxBinary); err != nil {
		return err
	}
	verifying()
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("Agent SHA256 校验失败")
	}
	if file.Chmod(0755) != nil || file.Sync() != nil || file.Close() != nil {
		return errors.New("升级文件写入失败")
	}
	return nil
}
