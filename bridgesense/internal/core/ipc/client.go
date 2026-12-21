package ipc

import (
	"bufio"
	"bytes"
	"context"
	"devbridge/internal/core/auth"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/tunnel"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
	tokenPath  string
}

func NewClient(cfg *config.Config) *Client {
	if runtime.GOOS != "windows" && strings.TrimSpace(cfg.AdminSocket) != "" {
		sock := cfg.AdminSocket
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sock)
			},
		}
		return &Client{
			baseURL:    "http://unix",
			httpClient: &http.Client{Transport: tr, Timeout: 10 * time.Second},
		}
	}
	addr := cfg.AdminAddr
	if addr == "" {
		addr = config.DefaultAdminAddr
	}
	return &Client{
		baseURL:    "http://" + addr,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		tokenPath:  config.DefaultIPCTokenPath(),
	}
}

func (c *Client) readToken() string {
	if c.tokenPath == "" {
		return ""
	}
	b, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (c *Client) doJSON(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.readToken(); tok != "" {
		req.Header.Set("X-DevBridge-Token", tok)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var errObj struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &errObj) == nil && strings.TrimSpace(errObj.Error) != "" {
			return errors.New(strings.TrimSpace(errObj.Error))
		}
		return fmt.Errorf("ipc error %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *Client) Status() (*StatusSnapshot, error) {
	var snap StatusSnapshot
	if err := c.doJSON(http.MethodGet, "/v1/status", nil, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (c *Client) Calibrate() (*calibrate.Report, error) {
	var rep calibrate.Report
	if err := c.doJSON(http.MethodPost, "/v1/calibrate", nil, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

func (c *Client) Inbox() ([]*auth.PendingAuth, error) {
	var items []*auth.PendingAuth
	if err := c.doJSON(http.MethodGet, "/v1/inbox", nil, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (c *Client) Approve(reqID, project string) (string, error) {
	var resp struct {
		SessionID string `json:"session_id"`
	}
	err := c.doJSON(http.MethodPost, "/v1/approve", ApproveRequest{ReqID: reqID, Project: project}, &resp)
	return resp.SessionID, err
}

func (c *Client) Deny(reqID, reason string) error {
	return c.doJSON(http.MethodPost, "/v1/deny", DenyRequest{ReqID: reqID, Reason: reason}, nil)
}

func (c *Client) SetMode(mode config.Mode) error {
	return c.doJSON(http.MethodPost, "/v1/mode", ModeRequest{Mode: mode}, nil)
}

func (c *Client) UpdateSetup(req SetupConfigRequest) error {
	return c.doJSON(http.MethodPost, "/v1/setup/config", req, nil)
}

func (c *Client) SetTunnel(req TunnelRequest) error {
	return c.doJSON(http.MethodPost, "/v1/tunnel", req, nil)
}

func (c *Client) WizardStartTrial() error {
	return c.doJSON(http.MethodPost, "/v1/wizard/start-trial", nil, nil)
}

func (c *Client) WizardProvisionPath(req tunnel.PathRouteRequest) (*tunnel.PathRouteResult, error) {
	var res tunnel.PathRouteResult
	if err := c.doJSON(http.MethodPost, "/v1/wizard/provision-path", req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) WizardProvisionFixed(req tunnel.ProvisionRequest) error {
	return c.doJSON(http.MethodPost, "/v1/wizard/provision-fixed", req, nil)
}

func (c *Client) WizardCancel() error {
	return c.doJSON(http.MethodPost, "/v1/wizard/cancel", nil, nil)
}

func (c *Client) WizardInstallCloudflared() error {
	return c.doJSON(http.MethodPost, "/v1/wizard/install-cloudflared", nil, nil)
}

func (c *Client) KillAll() error {
	return c.doJSON(http.MethodPost, "/v1/kill", nil, nil)
}

func (c *Client) StopDev(name string) error {
	return c.doJSON(http.MethodPost, "/v1/dev/stop", map[string]string{"name": name}, nil)
}

func (c *Client) Watch(ctx context.Context, onEvent func(Event)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/events", nil)
	if err != nil {
		return err
	}
	if tok := c.readToken(); tok != "" {
		req.Header.Set("X-DevBridge-Token", tok)
	}
	streamClient := &http.Client{Transport: c.httpClient.Transport}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return errors.New("watch failed: " + resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil && onEvent != nil {
			onEvent(ev)
		}
	}
	return sc.Err()
}

func (c *Client) RestartTunnel() error {
	return c.doJSON(http.MethodPost, "/v1/tunnel/restart", map[string]string{}, nil)
}

func (c *Client) AddWorkspaceFolder(path string, selectIt bool) error {
	return c.doJSON(http.MethodPost, "/v1/workspace/add", WorkspaceFolderRequest{Path: path, Select: selectIt}, nil)
}

func (c *Client) SelectWorkspaceFolder(path string) error {
	return c.doJSON(http.MethodPost, "/v1/workspace/select", WorkspaceFolderRequest{Path: path}, nil)
}

func (c *Client) ToggleFavoriteFolder(path string) error {
	return c.doJSON(http.MethodPost, "/v1/workspace/favorite", WorkspaceFolderRequest{Path: path}, nil)
}

func (c *Client) RemoveWorkspaceFolder(path string) error {
	return c.doJSON(http.MethodPost, "/v1/workspace/remove", WorkspaceFolderRequest{Path: path}, nil)
}

func (c *Client) RebindSession(sessionID, project string) error {
	return c.doJSON(http.MethodPost, "/v1/sessions/rebind", SessionActionRequest{SessionID: sessionID, Project: project}, nil)
}

func (c *Client) RevokeSession(sessionID string) error {
	return c.doJSON(http.MethodPost, "/v1/sessions/revoke", SessionActionRequest{SessionID: sessionID}, nil)
}

func (c *Client) ToggleDoor(path string) (config.DoorConfig, error) {
	var dc config.DoorConfig
	err := c.doJSON(http.MethodPost, "/v1/doors/toggle", WorkspaceFolderRequest{Path: path}, &dc)
	return dc, err
}
