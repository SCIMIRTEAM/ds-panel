package mofangfinance

import (
	"context"
	"errors"
	"strings"
	"time"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

var (
	_ upstream.HostDetailReader  = (*Adapter)(nil)
	_ upstream.PowerStatusReader = (*Adapter)(nil)
	_ upstream.OSLister          = (*Adapter)(nil)
	_ upstream.PasswordResetter  = (*Adapter)(nil)
	_ upstream.VNCProvider       = (*Adapter)(nil)
	_ upstream.MonitorChart      = (*Adapter)(nil)
	_ upstream.HostLogger        = (*Adapter)(nil)
)

func mapFinanceStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "active":
		return upstream.StatusActive
	case "pending", "provisioning":
		return upstream.StatusProvisioning
	case "suspended":
		return upstream.StatusSuspended
	case "deleted", "terminated", "cancelled", "canceled":
		return upstream.StatusTerminated
	default:
		return upstream.StatusUnknown
	}
}

func (a *Adapter) HostDetail(ctx context.Context, ref upstream.InstanceRef) (upstream.HostDetail, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return upstream.HostDetail{}, mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return upstream.HostDetail{}, err
	}
	h, err := c.Host(ctx, ref.RemoteID)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return upstream.HostDetail{}, upstream.ErrUnsupported
		}
		return upstream.HostDetail{}, err
	}
	return upstream.HostDetail{
		RemoteID:      firstNonEmpty(h.ID, ref.RemoteID),
		Name:          c.scrubSecrets(h.Name),
		Hostname:      c.scrubSecrets(h.Hostname),
		Status:        mapFinanceStatus(firstNonEmpty(h.Status, h.DomainStatus)),
		RawStatus:     firstNonEmpty(h.DomainStatus, h.Status),
		SuspendReason: c.scrubSecrets(h.SuspendReason),
		PowerStatus:   h.PowerStatus,
		PowerDes:      c.scrubSecrets(h.StatusDesc),
		IP:            h.IP,
		IPs:           h.IPs,
		Username:      h.Username,
		Password:      h.Password,
		Port:          h.Port,
		OS:            c.scrubSecrets(h.OS),
		ExpiresAt:     h.ExpiresAt,
		CPU:           h.CPU,
		MemoryMB:      h.MemoryMB,
		DiskGB:        h.DiskGB,
		DataDiskGB:    h.DataDiskGB,
		BandwidthMbps: h.Bandwidth,
		IPCount:       h.IPCount,
		Actions:       h.Actions,
		ActionsSet:    h.ActionsSet,
		ObservedAt:    time.Now().UTC(),
	}, nil
}

func (a *Adapter) PowerStatus(ctx context.Context, ref upstream.InstanceRef) (upstream.PowerInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return upstream.PowerInfo{}, mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return upstream.PowerInfo{}, err
	}
	st, des, err := c.PowerDetail(ctx, ref.RemoteID)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return upstream.PowerInfo{}, upstream.ErrUnsupported
		}
		return upstream.PowerInfo{}, err
	}
	return upstream.MapUpstreamPower(st, c.scrubSecrets(des)), nil
}

func (a *Adapter) OSList(ctx context.Context, ref upstream.InstanceRef) ([]upstream.OSImage, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return nil, mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	list, err := c.OSList(ctx, ref.RemoteID)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return nil, upstream.ErrUnsupported
		}
		return nil, err
	}
	out := make([]upstream.OSImage, 0, len(list))
	for _, o := range list {
		out = append(out, upstream.OSImage{
			ID:      o.ID,
			Family:  c.scrubSecrets(o.Family),
			Version: c.scrubSecrets(o.Version),
			Name:    c.scrubSecrets(o.Name),
		})
	}
	return out, nil
}

func (a *Adapter) ResetPassword(ctx context.Context, req upstream.ResetPasswordRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(req.Instance.RemoteID) || req.Password == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	c, err := a.open(ctx, req.Instance.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	if err := c.ResetPassword(ctx, req.Instance.RemoteID, req.Password); err != nil {
		if errors.Is(err, ErrNotSupported) {
			return upstream.OperationResult{}, upstream.ErrUnsupported
		}
		if err.Error() == alnumPasswordError {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeRejected,
				RemoteID:    req.Instance.RemoteID,
				ErrorCode:   upstream.ErrInvalidRequest,
				SafeMessage: alnumPasswordError,
			}, nil
		}
		return mofang.Failure(err)
	}
	now := time.Now().UTC()
	return upstream.OperationResult{
		Outcome:     upstream.OutcomeSucceeded,
		RemoteID:    req.Instance.RemoteID,
		EffectiveAt: &now,
	}, nil
}

func (a *Adapter) VNC(ctx context.Context, ref upstream.InstanceRef) (upstream.VNCInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return upstream.VNCInfo{}, mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return upstream.VNCInfo{}, err
	}
	info, err := c.VNC(ctx, ref.RemoteID)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return upstream.VNCInfo{}, upstream.ErrUnsupported
		}
		return upstream.VNCInfo{}, err
	}
	if info == nil {
		return upstream.VNCInfo{}, upstream.ErrUnsupported
	}
	return upstream.VNCInfo{
		PageURL:      info.PageURL,
		WebsocketURL: info.WebsocketURL,
		Password:     info.Password,
		Headers:      info.Headers,
	}, nil
}

func (a *Adapter) MonitorChart(ctx context.Context, ref upstream.InstanceRef, metric string, start, end time.Time) ([]upstream.MetricPoint, string, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return nil, "", mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return nil, "", err
	}
	pts, unit, err := c.MonitorChart(ctx, ref.RemoteID, metric, start, end)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return nil, "", upstream.ErrUnsupported
		}
		return nil, "", err
	}
	out := make([]upstream.MetricPoint, 0, len(pts))
	for _, p := range pts {
		out = append(out, upstream.MetricPoint{T: p.T, V: p.V})
	}
	return out, unit, nil
}

func (a *Adapter) Logs(ctx context.Context, ref upstream.InstanceRef) ([]upstream.HostLog, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return nil, mofang.ErrResponse
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	logs, err := c.Logs(ctx, ref.RemoteID)
	if err != nil {
		if errors.Is(err, ErrNotSupported) {
			return nil, upstream.ErrUnsupported
		}
		return nil, err
	}
	out := make([]upstream.HostLog, 0, len(logs))
	for _, l := range logs {
		out = append(out, upstream.HostLog{
			ID:       l.ID,
			Detail:   c.scrubSecrets(l.Detail),
			Operator: c.scrubSecrets(l.User),
			IP:       l.IP,
			Time:     l.Time,
		})
	}
	return out, nil
}
