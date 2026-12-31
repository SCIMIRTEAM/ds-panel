package mofangfinance

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Errors that classify an upstream answer without ever proving a rejection
// when the transport failed.
var (
	ErrOrderMismatch = errors.New("上游账单不匹配")
	ErrOrderRejected = errors.New("上游明确拒绝下单")
	ErrInvoiceUnpaid = errors.New("上游拒绝余额支付")
	ErrNotSupported  = errors.New("上游不支持该操作")
	ErrHostGone      = errors.New("上游主机不存在或已删除")
	ErrRouteMissing  = errors.New("上游接口不存在")
)

// Credentials configure one upstream member account.
type Credentials struct {
	BaseURL  string
	Username string
	Secret   string
	Options  map[string]string
}

// CallRecord is one upstream HTTP call after password-like fields are removed.
type CallRecord struct {
	Method     string
	Path       string
	Request    any
	Result     string
	Message    string
	DurationMS int
}

type Account struct {
	Username string `json:"username"`
	Balance  int64  `json:"balance"` // minor currency units
	Currency string `json:"currency"`
}

type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type OS struct {
	ID      string `json:"id"`
	Family  string `json:"family"`
	Version string `json:"version"`
	Name    string `json:"name"`
}

// ConfigOption mirrors an upstream configurable option (区域, 带宽, IP 数量, 操作系统 ...).
type ConfigOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Kind         string         `json:"kind"`
	Type         int            `json:"type"`
	Min          int            `json:"min,omitempty"`
	Max          int            `json:"max,omitempty"`
	Unit         string         `json:"unit,omitempty"`
	Choices      []ConfigChoice `json:"choices,omitempty"`
	InputType    string         `json:"input_type,omitempty"`
	Step         int            `json:"step,omitempty"`
	Configurable *bool          `json:"configurable,omitempty"`
	Selected     string         `json:"selected,omitempty"`
}

type ConfigChoice struct {
	ID    string           `json:"id"`
	Name  string           `json:"name"`
	Price map[string]int64 `json:"price,omitempty"`
}

type Product struct {
	ConfigSchema  json.RawMessage   `json:"config_schema,omitempty"`
	ID            string            `json:"id"`
	GroupID       string            `json:"group_id"`
	GroupName     string            `json:"group_name"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Type          string            `json:"type"`
	CPU           int               `json:"cpu"`
	MemoryMB      int               `json:"memory_mb"`
	DiskGB        int               `json:"disk_gb"`
	BandwidthMbps int               `json:"bandwidth_mbps"`
	IPCount       int               `json:"ip_count"`
	Prices        map[string]int64  `json:"prices"`
	Stock         int               `json:"stock"` // -1 unlimited
	OSList        []OS              `json:"os_list"`
	Options       []ConfigOption    `json:"options"`
	Fixed         map[string]string `json:"fixed,omitempty"`
}

// Offer is the stock and cost of one upstream product.
type Offer struct {
	ID     string
	Found  bool
	Hidden bool
	Stock  int
	Prices map[string]int64
	Error  string
}

type OrderRequest struct {
	UpstreamCycle     string
	ProductID         string
	Cycle             string
	Hostname          string
	Password          string
	OSID              string
	RandomPort        bool
	AreaID            string
	ExtraBandwidth    int
	ExtraIPs          int
	DataDiskGB        int
	CPU               int
	MemoryMB          int
	DiskGB            int
	BandwidthMbps     int
	IPCount           int
	TrafficGB         int
	RawConfig         map[string]any
	CustomerID        string
	ExternalServiceID string
	RequestID         string
}

type OrderResult struct {
	OrderID   string `json:"order_id"`
	InvoiceID string `json:"invoice_id"`
	HostID    string `json:"host_id"`
	Paid      int64  `json:"paid"`
}

type Host struct {
	VPCID         string     `json:"-"`
	ID            string     `json:"id"`
	ProductID     string     `json:"product_id"`
	Name          string     `json:"name"`
	Hostname      string     `json:"hostname"`
	Status        string     `json:"status"`
	DomainStatus  string     `json:"domainstatus,omitempty"`
	StatusDesc    string     `json:"status_desc,omitempty"`
	SuspendReason string     `json:"suspend_reason,omitempty"`
	PowerStatus   string     `json:"power_status"`
	IP            string     `json:"ip"`
	IPs           []string   `json:"ips"`
	Username      string     `json:"username"`
	Password      string     `json:"password"`
	Port          int        `json:"port"`
	OS            string     `json:"os"`
	Cycle         string     `json:"cycle"`
	Amount        int64      `json:"amount"`
	ExpiresAt     *time.Time `json:"expires_at"`
	CPU           int        `json:"cpu"`
	MemoryMB      int        `json:"memory_mb"`
	DiskGB        int        `json:"disk_gb"`
	DataDiskGB    int        `json:"data_disk_gb"`
	Bandwidth     int        `json:"bandwidth"`
	IPCount       int        `json:"ip_count"`
	HostType      string     `json:"host_type"`
	Actions       []string   `json:"actions,omitempty"`
	ActionsSet    bool       `json:"-"`

	PasswordOperationDone   bool `json:"-"`
	PasswordOperationFailed bool `json:"-"`
}

type VNCInfo struct {
	TLSConfig    *tls.Config       `json:"-"`
	WebsocketURL string            `json:"websocket_url,omitempty"`
	PageURL      string            `json:"page_url,omitempty"`
	Password     string            `json:"password,omitempty"`
	Headers      map[string]string `json:"-"`
}

type SecurityGroup struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Remark string `json:"remark"`
}

type SecurityRule struct {
	ID        string `json:"id"`
	Direction string `json:"direction"`
	Protocol  string `json:"protocol"`
	Port      string `json:"port"`
	CIDR      string `json:"cidr"`
	Action    string `json:"action"`
	Priority  int    `json:"priority"`
	Remark    string `json:"remark"`
}

type MetricPoint struct {
	T int64              `json:"t"`
	V map[string]float64 `json:"v"`
}

type HostLog struct {
	ID     string    `json:"id"`
	Time   time.Time `json:"time"`
	User   string    `json:"user"`
	Detail string    `json:"detail"`
	IP     string    `json:"ip"`
}

type ISO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SystemState is the live ISO and boot order of a host.
type SystemState struct {
	ISO       string
	ISOName   string
	BootOrder string
}

// Power actions.
const (
	PowerOn         = "on"
	PowerOff        = "off"
	PowerReboot     = "reboot"
	PowerHardOff    = "hard_off"
	PowerHardReboot = "hard_reboot"
)

// Capability keys an operator can turn on.
const (
	CapRescue   = "rescue"
	CapISO      = "iso"
	CapBoot     = "boot"
	CapSG       = "sg"
	CapChangeIP = "change_ip"
	CapUpgrade  = "upgrade"
	CapCharts   = "charts"
)

// Capabilities reads cap_<name>=1 from account options. Missing flags are off.
func Capabilities(opts map[string]string) map[string]bool {
	keys := []string{CapRescue, CapISO, CapBoot, CapSG, CapChangeIP, CapUpgrade, CapCharts}
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		v := strings.TrimSpace(opts["cap_"+k])
		out[k] = v == "1" || strings.EqualFold(v, "true")
	}
	return out
}

func apiStyle(opts map[string]string) string {
	style := strings.TrimSpace(opts["api_style"])
	if style == "" {
		style = strings.TrimSpace(opts["login_mode"])
	}
	if style == "" {
		style = "frontend"
	}
	return style
}

// ChartsEnabled is on for the frontend dialect unless cap_charts is 0 or false.
func ChartsEnabled(supplierType string, opts map[string]string) bool {
	if opts == nil {
		opts = map[string]string{}
	}
	v := strings.TrimSpace(opts["cap_charts"])
	if v == "0" || strings.EqualFold(v, "false") {
		return false
	}
	if v == "1" || strings.EqualFold(v, "true") {
		return true
	}
	return supplierType == "" || apiStyle(opts) != "v1"
}

// frontend reports the no-/v1 member API dialect.
func frontend(opts map[string]string) bool { return apiStyle(opts) != "v1" }

// CloudModuleHost reports a cloud-module host: its settings tabs are rendered
// as HTML and security groups belong to the upstream account.
func CloudModuleHost(supplierType string, opts map[string]string, hostType string) bool {
	return frontend(opts) && IsDcimCloud(hostType)
}

// AutoCaps turns on the settings features that are known to work for a cloud
// module host when the operator flag is missing.
func AutoCaps(supplierType string, opts map[string]string, hostType string, caps map[string]bool) map[string]bool {
	if caps == nil {
		caps = map[string]bool{}
	}
	if !CloudModuleHost(supplierType, opts, hostType) {
		return caps
	}
	for _, k := range []string{CapSG, CapISO, CapBoot} {
		v := strings.TrimSpace(opts["cap_"+k])
		if v == "0" || strings.EqualFold(v, "false") {
			caps[k] = false
			continue
		}
		caps[k] = true
	}
	return caps
}

// SecurityGroupScope distinguishes a known per-host scope from missing
// evidence. An unrecognized module must never default to per-host.
func SecurityGroupScope(supplierType string, opts map[string]string, hostType string) (account, known bool) {
	hostType = strings.ToLower(strings.TrimSpace(hostType))
	if hostType == "" || hostType == "unknown" {
		return false, false
	}
	if CloudModuleHost(supplierType, opts, hostType) {
		return true, true
	}
	if frontend(opts) {
		switch hostType {
		case "server", "dcim", "cloud", "kvm", "vps":
			return false, true
		default:
			return false, false
		}
	}
	return false, true
}

// flexInt accepts a JSON number or a numeric string, as panels disagree on
// how nextduedate is encoded.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), string(rune(34)))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(n)
	return nil
}
