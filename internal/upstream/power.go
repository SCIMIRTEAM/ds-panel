package upstream

import (
	"strings"
	"time"
)

func cleanPowerDesc(s string) string {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "", "on", "off", "ok", "success", "unknown", "waiting", "process", "suspend":
		return ""
	}
	return s
}

func PowerIsBusy(p PowerInfo) bool {
	return p.Task != "" || p.Status == PowerWaiting || p.Status == PowerProcess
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
		if d := cleanPowerDesc(p.Des); d != "" {
			return d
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
	case PowerWaiting, PowerProcess:
		if d := cleanPowerDesc(p.Des); d != "" {
			return d
		}
		if p.Status == PowerProcess {
			return "操作中"
		}
		return "处理中"
	}
	return cleanPowerDesc(p.Des)
}

// MapUpstreamPower normalizes common upstream power strings and Chinese task
// descriptions into PowerInfo. Definite on/off/suspend states win over stale
// busy descriptions.
func MapUpstreamPower(rawStatus, des string) PowerInfo {
	st := strings.ToLower(strings.TrimSpace(rawStatus))
	des = strings.TrimSpace(des)
	info := PowerInfo{Des: des}
	switch st {
	case "on", "running", "start", "started", "online", "poweron":
		info.Status = PowerOn
	case "off", "stop", "stopped", "shutdown", "offline", "hardoff", "poweroff":
		info.Status = PowerOff
	case "suspend", "suspended":
		info.Status = PowerSuspend
	case "rescue":
		info.Status = PowerRescue
	case "process", "processing":
		info.Status = PowerProcess
	case "waiting", "wait", "operating", "task", "busy":
		info.Status = PowerWaiting
	}
	if info.Status == PowerOn || info.Status == PowerOff || info.Status == PowerSuspend || info.Status == PowerRescue {
		return info.WithLabel()
	}
	task := inferPowerTask(rawStatus, des)
	if settled := settledPowerFromDesc(des); settled != "" && task == "" {
		info.Status = settled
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
		if info.Des == "" {
			info.Des = strings.TrimSpace(rawStatus)
		}
	}
	if info.Status == PowerWaiting || info.Status == PowerProcess {
		info.Task = TaskOperating
	}
	return info.WithLabel()
}

func settledPowerFromDesc(des string) string {
	if strings.Contains(des, "开机中") || strings.Contains(des, "关机中") ||
		strings.Contains(des, "重启中") || strings.Contains(des, "重装中") ||
		strings.Contains(des, "启动中") || strings.Contains(des, "停止中") {
		return ""
	}
	if strings.Contains(des, "运行") {
		return PowerOn
	}
	if strings.Contains(des, "关机") || strings.Contains(des, "停止") || strings.Contains(des, "已停") || strings.Contains(des, "已关") {
		return PowerOff
	}
	if strings.Contains(des, "挂起") || (strings.Contains(des, "暂停") && !strings.Contains(des, "中")) {
		return PowerSuspend
	}
	return ""
}

func inferPowerTask(status, des string) string {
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
	case strings.Contains(combined, "开机") || strings.Contains(combined, "启动中") || strings.Contains(low, "power on") || strings.Contains(low, "poweron"):
		return TaskBooting
	case strings.Contains(combined, "关机") || strings.Contains(low, "power off") || strings.Contains(low, "poweroff") || strings.Contains(low, "shutdown"):
		return TaskShuttingDown
	case strings.Contains(combined, "密码") || strings.Contains(low, "password"):
		return TaskResettingPassword
	case strings.Contains(combined, "救援") || strings.Contains(low, "rescue"):
		return TaskOperating
	case strings.Contains(combined, "中"):
		return TaskOperating
	}
	return ""
}

// TaskHintForAction returns the local busy hint stored immediately after a
// power action is accepted.
func TaskHintForAction(action string) PowerInfo {
	task, des := TaskOperating, "操作中"
	switch action {
	case PowerActionOn:
		task, des = TaskBooting, "开机中"
	case PowerActionOff, PowerActionHardOff:
		task, des = TaskShuttingDown, "关机中"
	case PowerActionReboot, PowerActionHardReboot:
		task, des = TaskRebooting, "重启中"
	}
	return PowerInfo{Status: PowerWaiting, Task: task, Des: des}.WithLabel()
}

func TaskHint(task string) PowerInfo {
	switch task {
	case TaskBooting, TaskShuttingDown, TaskRebooting, TaskReinstalling, TaskResettingPassword:
		p := PowerInfo{Status: PowerWaiting, Task: task}
		return p.WithLabel()
	default:
		return PowerInfo{Status: PowerWaiting, Task: TaskOperating, Des: "处理中"}.WithLabel()
	}
}

// MergeLocalTask keeps a recent local in-flight task visible while upstream
// power status is still lagging, and clears it as soon as upstream catches up.
func MergeLocalTask(saved PowerInfo, savedAt time.Time, current PowerInfo, now time.Time) PowerInfo {
	if saved.Task == "" {
		return current.WithLabel()
	}
	up := current.WithLabel()
	age := now.Sub(savedAt)
	if powerTaskReached(saved.Task, up) {
		return up
	}
	if PowerIsBusy(up) && age < 15*time.Minute {
		if up.Task == "" || up.Task == TaskOperating {
			up.Task = saved.Task
		}
		if cleanPowerDesc(up.Des) == "" {
			up.Des = saved.Des
		}
		return up.WithLabel()
	}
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

func powerTaskReached(task string, up PowerInfo) bool {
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
