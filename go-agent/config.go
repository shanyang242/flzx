package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"flzx-agent/internal/agent"
)

// Config holds the panel address and node secret for the agent.
type Config struct {
	Addr   string `json:"addr"`
	Secret string `json:"secret"`
}

// LoadConfig reads and validates config.json.
func LoadConfig(configPath string) (*Config, error) {
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("配置文件不存在: %s", configPath)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %v", err)
	}
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %v", err)
	}
	config.Addr = strings.TrimSpace(config.Addr)
	config.Secret = strings.TrimSpace(config.Secret)
	if _, err := agent.PanelHost(config.Addr); err != nil {
		return nil, err
	}
	if config.Secret == "" {
		return nil, fmt.Errorf("配置文件缺少节点密钥 secret")
	}
	return &config, nil
}

// ApplyEnvConfig writes FLZX_AGENT_ADDR and FLZX_AGENT_SECRET into config.json,
// creating it when missing. Used primarily for container deployments.
func ApplyEnvConfig(configPath string) error {
	addr := strings.TrimSpace(os.Getenv("FLZX_AGENT_ADDR"))
	secret := strings.TrimSpace(os.Getenv("FLZX_AGENT_SECRET"))
	if addr == "" && secret == "" {
		return nil
	}
	if addr != "" {
		if _, err := agent.PanelHost(addr); err != nil {
			return err
		}
	}

	var config Config
	if data, err := os.ReadFile(configPath); err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("解析配置文件失败: %v", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读取配置文件失败: %v", err)
	}
	if addr != "" {
		config.Addr = addr
	}
	if secret != "" {
		config.Secret = secret
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := writeConfigAtomic(configPath, data); err != nil {
		return err
	}
	if secret != "" {
		_ = os.Unsetenv("FLZX_AGENT_SECRET")
	}
	return nil
}

func writeConfigAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config.json.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
