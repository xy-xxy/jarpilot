package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jarpilot/internal/agent"
)

type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient() (*client, error) {
	paths := agent.NewPaths(dataDir)
	cfg, err := agent.LoadAgentConfig(paths.AgentConfig())
	if err != nil {
		return nil, err
	}
	return &client{
		base:  "http://" + cfg.ListenAddr,
		token: cfg.Token,
		http:  &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func (c *client) do(method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("X-JarPilot-Token", c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "No connection") {
			return fmt.Errorf("无法连接本机 agent (%s)，agent 可能未运行。\n先执行: jarpilot-agent start（服务方式）或 jarpilot-agent run（前台调试）", c.base)
		}
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s", e.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
