package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode"

	"ds-panel/internal/catalog"
	"ds-panel/internal/upstream"
	"github.com/lib/pq"
)

type ServiceDetail struct {
	Service
	Password string     `json:"password,omitempty"`
	Live     bool       `json:"live"`
	DetailAt *time.Time `json:"detailAt,omitempty"`
}

type ServiceTarget struct {
	Service   Service
	UserID    string
	AccountID string
	PluginID  string
	Enabled   bool
}

type remoteDetailCache struct {
	Username      string   `json:"username,omitempty"`
	Port          int      `json:"port,omitempty"`
	OS            string   `json:"os,omitempty"`
	CPU           int      `json:"cpu,omitempty"`
	MemoryMB      int      `json:"memoryMB,omitempty"`
	DiskGB        int      `json:"diskGB,omitempty"`
	DataDiskGB    int      `json:"dataDiskGB,omitempty"`
	BandwidthMbps int      `json:"bandwidthMbps,omitempty"`
	IPCount       int      `json:"ipCount,omitempty"`
	Actions       []string `json:"actions,omitempty"`
	ActionsSet    bool     `json:"actionsSet,omitempty"`
}

func setNullTime(dst **time.Time, value sql.NullTime) {
	if value.Valid {
		t := value.Time.UTC()
		*dst = &t
	}
}

func ComputeDaysLeft(exp *time.Time) *int { return computeDaysLeft(exp) }

func computeDaysLeft(exp *time.Time) *int {
	if exp == nil {
		return nil
	}
	days := int(math.Floor(time.Until(exp.UTC()).Hours() / 24))
	return &days
}

func applyCachedDetail(sv *Service, raw []byte) {
	sv.Actions = []string{}
	var m remoteDetailCache
	_ = json.Unmarshal(raw, &m)
	sv.Username, sv.Port, sv.OS = m.Username, m.Port, m.OS
	sv.CPU, sv.MemoryMB, sv.DiskGB, sv.DataDiskGB = m.CPU, m.MemoryMB, m.DiskGB, m.DataDiskGB
	sv.BandwidthMbps, sv.IPCount = m.BandwidthMbps, m.IPCount
	sv.DaysLeft = computeDaysLeft(sv.ExpiresAt)
	if len(m.Actions) > 0 {
		sv.Actions = append([]string{}, m.Actions...)
	}
}

func (s Store) FindServiceTarget(ctx context.Context, id string, admin bool) (ServiceTarget, error) {
	if !catalog.ValidID(id) {
		return ServiceTarget{}, ErrInvalid
	}
	list, err := s.List(ctx, url.Values{"id": {id}}, admin)
	if err != nil {
		return ServiceTarget{}, err
	}
	if len(list) == 0 {
		return ServiceTarget{}, ErrMissing
	}
	sv := list[0]
	var t ServiceTarget
	t.Service = sv
	err = s.Tx.QueryRowContext(ctx, `SELECT s.user_id,s.account_id,a.plugin_id,a.status='enabled'
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id WHERE s.id=$1`, id).Scan(
		&t.UserID, &t.AccountID, &t.PluginID, &t.Enabled,
	)
	return t, err
}

func InstanceCapabilities(adapter upstream.Adapter, caps *upstream.CapabilitySet) map[string]bool {
	_, power := adapter.(upstream.PowerController)
	powerCap := power && (caps == nil || caps.Power)
	_, reinstall := adapter.(upstream.Reinstaller)
	reinstallCap := reinstall && (caps == nil || caps.Reinstall)
	_, powerStatus := adapter.(upstream.PowerStatusReader)
	_, hostDetail := adapter.(upstream.HostDetailReader)
	_, resetPassword := adapter.(upstream.PasswordResetter)
	_, vnc := adapter.(upstream.VNCProvider)
	_, monitor := adapter.(upstream.MonitorChart)
	_, osList := adapter.(upstream.OSLister)
	_, logs := adapter.(upstream.HostLogger)
	return map[string]bool{
		"power":       powerCap,
		"powerStatus": powerStatus || hostDetail,
		"reinstall":   reinstallCap,
		"password":    resetPassword,
		"vnc":         vnc,
		"monitor":     monitor,
		"os":          osList,
		"logs":        logs,
		"hostDetail":  hostDetail,
	}
}

func moduleActionID(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "boot", "power_on", "poweron", "start":
		return "on"
	case "off", "shutdown", "power_off", "poweroff", "stop":
		return "off"
	case "reboot", "restart":
		return "reboot"
	case "hard_off", "force_off", "force_stop", "hardoff":
		return "hard_off"
	case "hard_reboot", "force_reboot", "hardreboot":
		return "hard_reboot"
	case "vnc", "console", "remote_console":
		return "vnc"
	case "reinstall", "rebuild", "os_reinstall":
		return "reinstall"
	case "crack_pass", "password", "reset_password", "resetpassword", "change_password":
		return "crack_pass"
	default:
		return ""
	}
}

func InstanceActions(capsMap map[string]bool, moduleActions []string, moduleSet bool) []string {
	var allowed map[string]bool
	if moduleSet && len(moduleActions) > 0 {
		allowed = map[string]bool{}
		for _, item := range moduleActions {
			if id := moduleActionID(item); id != "" {
				allowed[id] = true
			}
		}
	}
	order := []struct {
		id  string
		cap string
	}{
		{"on", "power"}, {"off", "power"}, {"reboot", "power"},
		{"hard_off", "power"}, {"hard_reboot", "power"},
		{"vnc", "vnc"}, {"reinstall", "reinstall"}, {"crack_pass", "password"},
	}
	out := []string{}
	for _, item := range order {
		if !capsMap[item.cap] {
			continue
		}
		if allowed != nil && !allowed[item.id] {
			continue
		}
		out = append(out, item.id)
	}
	return out
}

func powerFromHost(h upstream.HostDetail, fallback upstream.PowerInfo) upstream.PowerInfo {
	if strings.TrimSpace(h.PowerStatus) != "" || strings.TrimSpace(h.PowerDes) != "" {
		return upstream.MapUpstreamPower(h.PowerStatus, h.PowerDes)
	}
	return fallback
}

func (s Store) SavePowerState(ctx context.Context, serviceID string, info upstream.PowerInfo) error {
	if !catalog.ValidID(serviceID) {
		return ErrInvalid
	}
	info = info.WithLabel()
	_, err := s.Tx.ExecContext(ctx, `UPDATE services SET power_status=$2,power_task=$3,power_des=$4,
 power_updated_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND status<>'terminated'`,
		serviceID, info.Status, info.Task, info.Des)
	return err
}

func (s Store) SaveHostCache(ctx context.Context, serviceID string, h upstream.HostDetail, pw upstream.PowerInfo) error {
	if !catalog.ValidID(serviceID) {
		return ErrInvalid
	}
	meta := remoteDetailCache{
		Username: h.Username, Port: h.Port, OS: h.OS, CPU: h.CPU, MemoryMB: h.MemoryMB,
		DiskGB: h.DiskGB, DataDiskGB: h.DataDiskGB, BandwidthMbps: h.BandwidthMbps, IPCount: h.IPCount,
		Actions: h.Actions, ActionsSet: h.ActionsSet,
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	ips := h.IPs
	if h.IP != "" && len(ips) == 0 {
		ips = []string{h.IP}
	}
	if ips == nil {
		ips = []string{}
	}
	ip := h.IP
	if ip == "" && len(ips) > 0 {
		ip = ips[0]
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT power_status,power_task,power_des,power_updated_at FROM services WHERE id=$1 FOR UPDATE`, serviceID)
	if err != nil {
		return err
	}
	var oldStatus, oldTask, oldDes string
	var oldAt sql.NullTime
	var found bool
	for rows.Next() {
		found = true
		if err := rows.Scan(&oldStatus, &oldTask, &oldDes, &oldAt); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return ErrMissing
	}
	up := pw
	if h.PowerStatus != "" || h.PowerDes != "" {
		up = powerFromHost(h, pw)
	}
	merged := up.WithLabel()
	if oldTask != "" && oldAt.Valid {
		merged = upstream.MergeLocalTask(upstream.PowerInfo{Status: oldStatus, Task: oldTask, Des: oldDes}.WithLabel(), oldAt.Time.UTC(), up, time.Now().UTC())
	}
	_, err = s.Tx.ExecContext(ctx, `UPDATE services SET ip=$2,ips=$3,remote_detail=$4,power_status=$5,power_task=$6,power_des=$7,
 expires_at=CASE WHEN $8::timestamptz IS NOT NULL AND status NOT IN ('terminating','terminated')
   AND NOT EXISTS(SELECT FROM service_operations WHERE service_id=services.id AND action='renew'
     AND state IN ('queued','running','pending','checking','uncertain','manual')) THEN $8 ELSE expires_at END,
 power_updated_at=CASE WHEN power_status IS DISTINCT FROM $5 OR power_task IS DISTINCT FROM $6 OR power_des IS DISTINCT FROM $7
 THEN clock_timestamp() ELSE coalesce(power_updated_at,clock_timestamp()) END,updated_at=clock_timestamp()
 WHERE id=$1 AND status<>'terminated'`, serviceID, ip, pq.Array(ips), string(raw), merged.Status, merged.Task, merged.Des, h.ExpiresAt)
	return err
}

func ActionLabel(action string) string {
	switch action {
	case "provision":
		return "开通"
	case "renew":
		return "续费"
	case "suspend":
		return "暂停"
	case "resume":
		return "恢复"
	case "terminate":
		return "终止"
	case "power":
		return "电源操作"
	case "reinstall":
		return "重装系统"
	case "password":
		return "重置密码"
	case "on":
		return "开机"
	case "off":
		return "关机"
	case "reboot":
		return "重启"
	case "hard_off":
		return "强制关机"
	case "hard_reboot":
		return "强制重启"
	default:
		return "实例变更"
	}
}

func StateLabel(state string) string {
	switch state {
	case "succeeded":
		return "已完成"
	case "pending", "checking", "running", "queued":
		return "处理中"
	case "rejected":
		return "未通过"
	case "manual", "uncertain":
		return "待核对"
	default:
		return "已提交"
	}
}

func cleanLogDetail(action, kind, raw string) string {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return ActionLabel(action) + " · " + StateLabel(kind)
		}
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
		return ActionLabel(action) + " · 操作记录"
	}
	// Surface Chinese adapter messages directly; map technical English strings to concise Chinese labels.
	chinese := strings.IndexFunc(raw, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
	if chinese && len(raw) <= 160 {
		return raw
	}
	switch kind {
	case "created":
		return ActionLabel(action) + "指令已提交"
	case "result":
		return ActionLabel(action) + "执行结果已确认"
	case "lookup":
		return ActionLabel(action) + "结果已核对"
	case "backoff":
		return ActionLabel(action) + "等待上游确认"
	case "escalated":
		return ActionLabel(action) + "已转人工核对"
	default:
		return ActionLabel(action) + " · 操作记录"
	}
}

type InstanceLogEntry struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	Outcome   string    `json:"outcome,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	Source    string    `json:"source"`
}

func (s Store) LocalLogs(ctx context.Context, serviceID string) ([]InstanceLogEntry, error) {
	if !catalog.ValidID(serviceID) {
		return nil, ErrInvalid
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT e.id,op.action,e.kind,e.outcome,e.message,e.occurred_at
 FROM service_operation_events e JOIN service_operations op ON op.id=e.operation_id
 WHERE e.service_id=$1 ORDER BY e.occurred_at DESC,e.id DESC LIMIT 100`, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstanceLogEntry{}
	for rows.Next() {
		var item InstanceLogEntry
		var raw string
		if err := rows.Scan(&item.ID, &item.Action, &item.Kind, &item.Outcome, &raw, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.CreatedAt = item.CreatedAt.UTC()
		item.Source = "local"
		item.Detail = cleanLogDetail(item.Action, item.Kind, raw)
		out = append(out, item)
	}
	return out, rows.Err()
}

func ValidInstancePassword(pw string) bool {
	if len(pw) < 7 || len(pw) > 128 {
		return false
	}
	for _, r := range pw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func ValidOSID(id string) bool {
	return len(id) > 0 && len(id) <= 128 && strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) == -1
}
