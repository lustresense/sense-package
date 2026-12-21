package tunnel

import (
	"context"
	"regexp"
	"sync"
)

const (
	WizardIdle         = "IDLE"
	WizardCheckingDNS  = "CHECKING_DNS"
	WizardNeedApexConf = "NEED_APEX_CONFIRM"
	WizardWaitingLogin = "WAITING_LOGIN"
	WizardCreating     = "CREATING_TUNNEL"
	WizardRoutingDNS   = "ROUTING_DNS"
	WizardWritingCfg   = "WRITING_CONFIG"
	WizardStarting     = "STARTING_TUNNEL"
	WizardConnected    = "CONNECTED"
	WizardInstallingCF = "INSTALLING_CF"
	WizardCanceled     = "CANCELED"
	WizardError        = "ERROR"
)

var (
	hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	cfAuthRe   = regexp.MustCompile(`https://dash\.cloudflare\.com/[^\s"'<>]+`)
	uuidRe     = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	sha256Re   = regexp.MustCompile(`[0-9a-fA-F]{64}`)
)

type ProvisionRequest struct {
	Hostname     string `json:"hostname"`
	IsApex       bool   `json:"is_apex"`
	ForceApex    bool   `json:"force_apex"`
	ForceRelogin bool   `json:"force_relogin"`
}

type WizardStatus struct {
	Active   bool   `json:"active"`
	Step     string `json:"step"`
	Message  string `json:"message,omitempty"`
	AuthURL  string `json:"auth_url,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	Error    string `json:"error,omitempty"`
}

type ProvisionResult struct {
	Hostname   string
	TunnelID   string
	TunnelName string
	ConfigFile string
}

type Provisioner struct {
	mu      sync.RWMutex
	status  WizardStatus
	cancel  context.CancelFunc
	onEvent EventFunc
}

func NewProvisioner(onEvent EventFunc) *Provisioner {
	return &Provisioner{
		status:  WizardStatus{Step: WizardIdle},
		onEvent: onEvent,
	}
}

func (p *Provisioner) Status() WizardStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.status
}

func (p *Provisioner) setState(active bool, step, msg, authURL, host, errMsg string) {
	p.mu.Lock()
	p.status = WizardStatus{
		Active:   active,
		Step:     step,
		Message:  msg,
		AuthURL:  authURL,
		Hostname: host,
		Error:    errMsg,
	}
	st := p.status
	p.mu.Unlock()

	if p.onEvent != nil {
		ev := "wizard.progress"
		if authURL != "" && step == WizardWaitingLogin {
			ev = "wizard.auth_url"
		}
		p.onEvent(ev, map[string]any{
			"active":   st.Active,
			"step":     st.Step,
			"message":  st.Message,
			"auth_url": st.AuthURL,
			"hostname": st.Hostname,
			"error":    st.Error,
		})
	}
}

func (p *Provisioner) Cancel() {
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.mu.Unlock()
	p.setState(false, WizardCanceled, "Proses setup tunnel dibatalkan.", "", "", "")
}

// ValidateHostname sanitizes and strictly validates an RFC 1123 hostname to prevent YAML/CLI injection.
