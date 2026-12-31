package mock

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"

	"ds-panel/internal/upstream"
)

func (a Adapter) executeControl(ctx context.Context, accountID, action, remoteID string, header upstream.OperationHeader, extra map[string]string, secret string) (upstream.OperationResult, error) {
	if header.OperationID == "" || header.IdempotencyKey == "" || header.ServiceID == "" || header.ExpectedVersion < 1 {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "缺少操作请求头"}, nil
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	defer tx.Rollback()
	acc, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	existing, found, err := loadOp(ctx, tx, accountID, header.IdempotencyKey, "")
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if found {
		if err := tx.Commit(); err != nil {
			return upstream.OperationResult{}, err
		}
		return opToResult(existing, acc.vnow), nil
	}

	op := storedOp{
		requestKey:   header.IdempotencyKey,
		operationID:  header.OperationID,
		remoteTaskID: "mock-task-" + strings.ReplaceAll(header.OperationID, "-", "")[:16],
		action:       action,
		remoteID:     remoteID,
		serviceRef:   header.ServiceID,
	}
	var curStatus string
	var rev int64
	err = tx.QueryRowContext(ctx, `SELECT status,revision FROM mock_instances WHERE account_id=$1 AND remote_id=$2 FOR UPDATE`,
		accountID, remoteID).Scan(&curStatus, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		op.outcome = string(upstream.OutcomeRejected)
		op.errorCode = string(upstream.ErrNotFound)
		op.safeMessage = "模拟实例不存在"
	} else if err != nil {
		return upstream.OperationResult{}, err
	} else if curStatus == upstream.StatusTerminated {
		op.outcome = string(upstream.OutcomeRejected)
		op.errorCode = string(upstream.ErrConflict)
		op.safeMessage = "已终止的模拟实例无法操作"
	} else {
		switch action {
		case "power":
			pstate := ""
			switch extra["powerAction"] {
			case upstream.PowerActionOn:
				pstate = "on"
			case upstream.PowerActionOff, upstream.PowerActionHardOff:
				pstate = "off"
			case upstream.PowerActionReboot, upstream.PowerActionHardReboot:
				pstate = "on"
			}
			if pstate == "" {
				op.outcome = string(upstream.OutcomeRejected)
				op.errorCode = string(upstream.ErrInvalidRequest)
				op.safeMessage = "电源操作无效"
			} else {
				err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET power_state=$3,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, remoteID, pstate, acc.vnow).Scan(&rev)
			}
		case "reinstall":
			osName := extra["osName"]
			if osName == "" {
				osName = extra["osId"]
			}
			pw := secret
			if pw == "" {
				err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET os_name=$3,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, remoteID, osName, acc.vnow).Scan(&rev)
			} else {
				err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET os_name=$3,login_password=$5,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, remoteID, osName, acc.vnow, pw).Scan(&rev)
			}
		case "password":
			if secret == "" {
				op.outcome = string(upstream.OutcomeRejected)
				op.errorCode = string(upstream.ErrInvalidRequest)
				op.safeMessage = "新密码不能为空"
			} else {
				err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET login_password=$3,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, remoteID, secret, acc.vnow).Scan(&rev)
			}
		}
		if err != nil {
			return upstream.OperationResult{}, err
		}
		if op.outcome == "" {
			op.outcome = string(upstream.OutcomeSucceeded)
			op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
			op.revision = rev
			switch action {
			case "power":
				op.safeMessage = "模拟电源操作已执行"
			case "reinstall":
				op.safeMessage = "模拟系统已重装"
			case "password":
				op.safeMessage = "模拟密码已重置"
			}
		}
	}

	safeExtra := map[string]string{}
	for k, v := range extra {
		safeExtra[k] = v
	}
	rawPayload, err := json.Marshal(safeExtra)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mock_operations(account_id,request_key,operation_id,remote_task_id,action,remote_id,service_ref,
 outcome,error_code,safe_message,effective_at,revision,payload,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14)`,
		accountID, op.requestKey, op.operationID, op.remoteTaskID, op.action, op.remoteID, op.serviceRef,
		op.outcome, op.errorCode, op.safeMessage, op.effectiveAt, op.revision, string(rawPayload), acc.vnow)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return upstream.OperationResult{}, err
	}
	return opToResult(op, acc.vnow), nil
}

func (a Adapter) Power(ctx context.Context, req upstream.PowerRequest) (upstream.OperationResult, error) {
	if !upstream.ValidPowerAction(req.Action) {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "电源操作无效"}, nil
	}
	return a.executeControl(ctx, req.Instance.AccountID, "power", req.Instance.RemoteID, req.OperationHeader,
		map[string]string{"powerAction": req.Action}, "")
}

func (a Adapter) Reinstall(ctx context.Context, req upstream.ReinstallRequest) (upstream.OperationResult, error) {
	if strings.TrimSpace(req.OSID) == "" {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "缺少系统镜像"}, nil
	}
	name := req.OSID
	for _, os := range mockOSList() {
		if os.ID == req.OSID {
			name = os.Name
			break
		}
	}
	return a.executeControl(ctx, req.Instance.AccountID, "reinstall", req.Instance.RemoteID, req.OperationHeader,
		map[string]string{"osId": req.OSID, "osGroup": req.OSGroup, "osName": name}, req.Password)
}

func (a Adapter) ResetPassword(ctx context.Context, req upstream.ResetPasswordRequest) (upstream.OperationResult, error) {
	return a.executeControl(ctx, req.Instance.AccountID, "password", req.Instance.RemoteID, req.OperationHeader,
		map[string]string{}, req.Password)
}

func (a Adapter) PowerStatus(ctx context.Context, ref upstream.InstanceRef) (upstream.PowerInfo, error) {
	var state string
	err := a.DB.QueryRowContext(ctx, `SELECT power_state FROM mock_instances WHERE account_id=$1 AND remote_id=$2`,
		ref.AccountID, ref.RemoteID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return upstream.PowerInfo{Status: upstream.PowerUnknown}.WithLabel(), nil
	}
	if err != nil {
		return upstream.PowerInfo{}, err
	}
	return upstream.MapUpstreamPower(state, ""), nil
}

func (a Adapter) HostDetail(ctx context.Context, ref upstream.InstanceRef) (upstream.HostDetail, error) {
	var h upstream.HostDetail
	var expires time.Time
	var pstate, powerOS string
	var sourceRaw []byte
	var sku string
	err := a.DB.QueryRowContext(ctx, `SELECT i.remote_id,i.status,i.raw_status,i.expires_at,i.updated_at,i.power_state,i.username,i.ssh_port,i.os_name,i.login_password,
 i.remote_sku,coalesce(p.source_data,'{}'::jsonb) FROM mock_instances i
 LEFT JOIN services s ON s.id=i.service_ref LEFT JOIN products p ON p.id=s.product_id
 WHERE i.account_id=$1 AND i.remote_id=$2`, ref.AccountID, ref.RemoteID).Scan(
		&h.RemoteID, &h.Status, &h.RawStatus, &expires, &h.ObservedAt, &pstate, &h.Username, &h.Port, &powerOS, &h.Password,
		&sku, &sourceRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return upstream.HostDetail{}, errors.New("mock host not found")
	}
	if err != nil {
		return upstream.HostDetail{}, err
	}
	_ = powerOS
	h.OS = powerOS
	h.PowerStatus = pstate
	h.ExpiresAt = &expires
	h.ObservedAt = h.ObservedAt.UTC()
	var spec struct {
		CPU           int `json:"cpu"`
		MemoryMB      int `json:"memoryMB"`
		DiskGB        int `json:"diskGB"`
		BandwidthMbps int `json:"bandwidthMbps"`
		IPCount       int `json:"ipCount"`
	}
	_ = json.Unmarshal(sourceRaw, &spec)
	if spec.CPU == 0 {
		if strings.Contains(sku, "demo-2") {
			spec.CPU, spec.MemoryMB, spec.DiskGB, spec.BandwidthMbps = 4, 8192, 80, 30
		} else {
			spec.CPU, spec.MemoryMB, spec.DiskGB, spec.BandwidthMbps = 2, 2048, 40, 10
		}
	}
	if spec.IPCount < 1 {
		spec.IPCount = 1
	}
	h.CPU, h.MemoryMB, h.DiskGB, h.BandwidthMbps, h.IPCount = spec.CPU, spec.MemoryMB, spec.DiskGB, spec.BandwidthMbps, spec.IPCount
	sum := sha256.Sum256([]byte(ref.RemoteID))
	primary := "192.0.2." + itoaSmall(int(sum[0]%200)+20)
	h.IP = primary
	for i := 0; i < spec.IPCount && i < 16; i++ {
		ip := primary
		if i > 0 {
			ip = "198.51.100." + itoaSmall(int(sum[(i+1)%32]%200)+20)
		}
		h.IPs = append(h.IPs, ip)
	}
	h.Actions = []string{"on", "off", "reboot", "hard_off", "hard_reboot", "vnc", "reinstall", "crack_pass"}
	h.ActionsSet = true
	return h, nil
}

func itoaSmall(n int) string {
	if n >= 100 {
		return string(rune('0'+n/100)) + string(rune('0'+(n/10)%10)) + string(rune('0'+n%10))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func mockOSList() []upstream.OSImage {
	return []upstream.OSImage{
		{ID: "ubuntu-24.04", Family: "Ubuntu", Version: "24.04", Name: "Ubuntu 24.04 64位"},
		{ID: "debian-12", Family: "Debian", Version: "12", Name: "Debian 12 64位"},
		{ID: "windows-2022", Family: "Windows", Version: "2022", Name: "Windows Server 2022"},
	}
}

func (a Adapter) OSList(ctx context.Context, ref upstream.InstanceRef) ([]upstream.OSImage, error) {
	return mockOSList(), nil
}

func (a Adapter) VNC(ctx context.Context, ref upstream.InstanceRef) (upstream.VNCInfo, error) {
	return upstream.VNCInfo{
		PageURL:  "https://console.example.invalid/session/" + url.PathEscape(ref.RemoteID),
		Password: "demo-console",
	}, nil
}

func (a Adapter) MonitorChart(ctx context.Context, ref upstream.InstanceRef, metric string, start, end time.Time) ([]upstream.MetricPoint, string, error) {
	unit := "%"
	switch metric {
	case "cpu", "memory":
	default:
		if metric == "disk" {
			unit = "KB/s"
		} else if metric == "net" {
			unit = "Mbps"
		} else {
			return nil, "", upstream.ErrUnsupported
		}
	}
	if !end.After(start) {
		return []upstream.MetricPoint{}, unit, nil
	}
	const n = 60
	step := end.Sub(start) / n
	seed := float64(0)
	for _, b := range []byte(ref.RemoteID + metric) {
		seed += float64(b%13) / 10
	}
	pts := make([]upstream.MetricPoint, 0, n)
	for i := 0; i < n; i++ {
		base := 18 + 14*math.Abs(math.Sin(float64(i)/9+seed)) + float64((i*7)%9)
		v := map[string]float64{}
		switch metric {
		case "cpu":
			v["cpu"] = math.Round(base*10) / 10
		case "memory":
			v["memory"] = math.Round((42+seed*4+6*math.Sin(float64(i)/12))*10) / 10
		case "disk":
			v["read"] = math.Round((base*8)*10) / 10
			v["write"] = math.Round((base*5)*10) / 10
		case "net":
			v["in"] = math.Round((base/3)*10) / 10
			v["out"] = math.Round((base/5)*10) / 10
		}
		pts = append(pts, upstream.MetricPoint{T: start.Add(step * time.Duration(i)).Unix(), V: v})
	}
	return pts, unit, nil
}

func (a Adapter) Logs(ctx context.Context, ref upstream.InstanceRef) ([]upstream.HostLog, error) {
	now := time.Now().UTC()
	return []upstream.HostLog{
		{ID: "upstream-boot", Time: now.Add(-2 * time.Hour), Detail: "实例远程连接状态正常", Operator: "系统"},
		{ID: "upstream-check", Time: now.Add(-time.Hour), Detail: "上游平台健康检查通过", Operator: "系统"},
	}, nil
}
