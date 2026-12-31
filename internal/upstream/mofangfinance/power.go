package mofangfinance

import (
	"strings"
	"time"
)

const (
	PowerWaiting = "waiting"
	PowerProcess = "process"
	PowerSuspend = "suspend"
	PowerRescue  = "rescue"
	PowerUnknown = "unknown"
)

const (
	TaskBooting           = "booting"
	TaskShuttingDown      = "shutting_down"
	TaskRebooting         = "rebooting"
	TaskReinstalling      = "reinstalling"
	TaskResettingPassword = "resetting_password"
	TaskOperating         = "operating"
)

// PowerInfo is the machine's runtime state. It is not the service status
// (active / suspended / deleted) from domainstatus.
type PowerInfo struct {
	Status string `json:"status"`
	Task   string `json:"task"`
	Des    string `json:"des"`
	Label  string `json:"label"`
	Busy   bool   `json:"busy"`
}

// ParseProvisionPower reads a POST /provision/default func=status data payload.
// data may be a string, an object, or an object whose status field is itself an object.
// Status comes from status, then power_status, then power.
// The description comes from des, then desc, then msg, then task.
func ParseProvisionPower(data any) (status, des string) {
	switch v := data.(type) {
	case string:
		return strings.TrimSpace(v), ""
	case map[string]any:
		if nested, ok := v["status"].(map[string]any); ok {
			return ParseProvisionPower(nested)
		}
		status = powerField(v, "status", "power_status", "power")
		des = powerField(v, "des", "desc", "msg", "task")
		return status, des
	default:
		return "", ""
	}
}

func powerField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		s := strings.TrimSpace(powerStrOf(m[k]))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return ""
}

func PowerIsBusy(p PowerInfo) bool {
	if p.Task != "" {
		return true
	}
	return p.Status == PowerWaiting || p.Status == PowerProcess
}

func (p PowerInfo) WithLabel() PowerInfo {
	p.Label = powerLabel(p)
	p.Busy = PowerIsBusy(p)
	return p
}

func powerLabel(p PowerInfo) string {
	if p.Task == "" && p.Status == "" {
		return ""
	}
	switch p.Task {
	case TaskBooting:
		return "开机中"
	case TaskShuttingDown:
		return "关机中"
	case TaskRebooting:
		return "重启中"
	case TaskReinstalling:
		return "重装中"
	case TaskResettingPassword:
		return "重置密码中"
	case TaskOperating:
		if d := cleanDes(p.Des); d != "" {
			return d
		}
		if p.Status == PowerProcess {
			return "操作中"
		}
		return "处理中"
	}
	switch p.Status {
	case PowerOn:
		return "运行中"
	case PowerOff:
		return "已关机"
	case PowerSuspend:
		return "已挂起"
	case PowerRescue:
		return "救援模式"
	case PowerWaiting:
		if d := cleanDes(p.Des); d != "" {
			return d
		}
		return "处理中"
	case PowerProcess:
		if d := cleanDes(p.Des); d != "" {
			return d
		}
		return "操作中"
	}
	if d := cleanDes(p.Des); d != "" {
		return d
	}
	return ""
}

func cleanDes(des string) string {
	d := strings.TrimSpace(des)
	switch strings.ToLower(d) {
	case "", "on", "off", "ok", "success", "unknown", "waiting", "process", "suspend":
		return ""
	}
	return d
}

// MapUpstreamPower normalizes a ZJMF provision status plus its description.
// A definite on, off, or suspend wins over a leftover 「开机中」 description.
func MapUpstreamPower(rawStatus, des string) PowerInfo {
	st := strings.ToLower(strings.TrimSpace(rawStatus))
	des = strings.TrimSpace(des)
	info := PowerInfo{Des: des}
	switch st {
	case "on", "running", "start", "started", "online":
		info.Status = PowerOn
	case "off", "stop", "stopped", "shutdown", "offline", "hardoff":
		info.Status = PowerOff
	case "suspend", "suspended":
		info.Status = PowerSuspend
	case "process", "processing":
		info.Status = PowerProcess
	case "waiting", "wait", "operating", "task", "busy":
		info.Status = PowerWaiting
	case "rescue":
		info.Status = PowerRescue
	}
	if info.Status == PowerOn || info.Status == PowerOff || info.Status == PowerSuspend || info.Status == PowerRescue {
		info.Task = ""
		return info.WithLabel()
	}
	task := inferTask(rawStatus, des)
	if settled := settledFromDes(des); settled != "" && task == "" {
		info.Status = settled
		info.Task = ""
		return info.WithLabel()
	}
	if task != "" {
		if info.Status == "" || info.Status == PowerUnknown {
			info.Status = PowerWaiting
		}
		info.Task = task
		return info.WithLabel()
	}
	if info.Status == "" {
		info.Status = PowerUnknown
		if info.Des == "" && strings.TrimSpace(rawStatus) != "" {
			info.Des = strings.TrimSpace(rawStatus)
		}
	}
	if info.Status == PowerWaiting || info.Status == PowerProcess {
		info.Task = TaskOperating
	}
	return info.WithLabel()
}

func settledFromDes(des string) string {
	if strings.Contains(des, "开机中") || strings.Contains(des, "关机中") ||
		strings.Contains(des, "重启中") || strings.Contains(des, "重装中") ||
		strings.Contains(des, "启动中") || strings.Contains(des, "停止中") {
		return ""
	}
	if strings.Contains(des, "运行") {
		return PowerOn
	}
	if strings.Contains(des, "关机") || strings.Contains(des, "停止") ||
		strings.Contains(des, "已停") || strings.Contains(des, "已关") {
		return PowerOff
	}
	if strings.Contains(des, "挂起") || (strings.Contains(des, "暂停") && !strings.Contains(des, "中")) {
		return PowerSuspend
	}
	return ""
}

func inferTask(status, des string) string {
	combined := strings.TrimSpace(status + " " + des)
	if strings.Contains(combined, "运行") || strings.Contains(combined, "已停") || strings.Contains(combined, "已关") {
		return ""
	}
	low := strings.ToLower(combined)
	switch {
	case strings.Contains(combined, "重装") || strings.Contains(low, "reinstall") || strings.Contains(low, "rebuild"):
		return TaskReinstalling
	case strings.Contains(combined, "重启") || strings.Contains(low, "reboot") || strings.Contains(low, "restart"):
		return TaskRebooting
	case strings.Contains(combined, "开机") || strings.Contains(combined, "启动中") ||
		strings.Contains(low, "power on") || strings.Contains(low, "poweron"):
		return TaskBooting
	case strings.Contains(combined, "关机") || strings.Contains(low, "power off") ||
		strings.Contains(low, "poweroff") || strings.Contains(low, "shutdown"):
		return TaskShuttingDown
	case strings.Contains(combined, "密码") || strings.Contains(low, "crack") || strings.Contains(low, "password"):
		return TaskResettingPassword
	case strings.Contains(combined, "救援") || strings.Contains(low, "rescue"):
		return TaskOperating
	case strings.Contains(combined, "中"):
		return TaskOperating
	}
	return ""
}

// TaskHint is the local in-flight state written before the upstream call returns.
func TaskHint(task string) PowerInfo {
	des := ""
	switch task {
	case TaskBooting:
		des = "开机中"
	case TaskShuttingDown:
		des = "关机中"
	case TaskRebooting:
		des = "重启中"
	case TaskReinstalling:
		des = "重装中"
	case TaskResettingPassword:
		des = "重置密码中"
	default:
		task = TaskOperating
		des = "操作中"
	}
	return PowerInfo{Status: PowerWaiting, Task: task, Des: des}.WithLabel()
}

// MergeLocalTask combines a locally recorded action with a later upstream read.
// now is injected so the time windows can be tested.
func MergeLocalTask(saved PowerInfo, savedAt time.Time, upstream PowerInfo, now time.Time) PowerInfo {
	if saved.Task == "" {
		return upstream.WithLabel()
	}
	up := upstream.WithLabel()
	age := now.Sub(savedAt)
	if taskReached(saved.Task, up) {
		return up
	}
	if PowerIsBusy(up) && age < 15*time.Minute {
		if up.Task == "" || up.Task == TaskOperating {
			up.Task = saved.Task
		}
		if cleanDes(up.Des) == "" {
			up.Des = saved.Des
		}
		return up.WithLabel()
	}
	// 魔方 often keeps the previous on/off for a short time after the call.
	if taskLagging(saved.Task, up) && age < 2*time.Minute {
		return saved.WithLabel()
	}
	if saved.Task == TaskRebooting && age < 45*time.Second && up.Status == PowerOn && !PowerIsBusy(up) {
		return saved.WithLabel()
	}
	if age < 15*time.Minute && up.Status == PowerUnknown {
		return saved.WithLabel()
	}
	return up
}

func taskReached(task string, up PowerInfo) bool {
	if PowerIsBusy(up) {
		return false
	}
	switch task {
	case TaskBooting:
		return up.Status == PowerOn
	case TaskShuttingDown:
		return up.Status == PowerOff || up.Status == PowerSuspend
	case TaskResettingPassword:
		return up.Status == PowerOn || up.Status == PowerOff
	}
	return false
}

func taskLagging(task string, up PowerInfo) bool {
	if PowerIsBusy(up) {
		return false
	}
	switch task {
	case TaskBooting:
		return up.Status == PowerOff
	case TaskShuttingDown:
		return up.Status == PowerOn
	}
	return false
}

func powerStrOf(v any) string { return strOf(v) }
