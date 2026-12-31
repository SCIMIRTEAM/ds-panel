package mofangv10

import (
	"context"
	"slices"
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
)

func (a *Adapter) HostDetail(ctx context.Context, ref upstream.InstanceRef) (upstream.HostDetail, error) {
	info, err := a.Host(ctx, ref)
	if err != nil {
		return upstream.HostDetail{}, err
	}
	status := upstream.StatusUnknown
	switch info.Status {
	case "active":
		status = upstream.StatusActive
	case "pending":
		status = upstream.StatusProvisioning
	case "suspended":
		status = upstream.StatusSuspended
	case "deleted":
		status = upstream.StatusTerminated
	}
	return upstream.HostDetail{
		RemoteID:      info.ID,
		Name:          info.Name,
		Status:        status,
		RawStatus:     info.RawStatus,
		SuspendReason: info.SuspendReason,
		IP:            info.IP,
		IPs:           info.IPs,
		IPCount:       info.IPCount,
		Username:      info.Username,
		Password:      info.Password,
		Port:          info.Port,
		OS:            info.ImageName,
		ExpiresAt:     info.ExpiresAt,
		Actions:       info.Actions,
		ActionsSet:    true,
		ObservedAt:    time.Now().UTC(),
	}, nil
}

func (a *Adapter) OSList(ctx context.Context, ref upstream.InstanceRef) ([]upstream.OSImage, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return nil, mofang.ErrResponse
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	info, module, err := resolveHostModule(ctx, s, ref.RemoteID)
	if err != nil {
		return nil, err
	}
	if module != ModuleFinance || !mofang.ValidID(info.ProductID) {
		return nil, upstream.ErrUnsupported
	}
	res, err := s.Get(ctx, "/product/"+info.ProductID+"/remf_finance_common/order_page", nil)
	if err != nil {
		return nil, err
	}
	d := res.Data()
	if d == nil || (d["option"] == nil && res["option"] != nil) {
		d = res
	}
	var out []upstream.OSImage
	for _, row := range d.Rows("option", "options") {
		o := mofang.Obj(row)
		if o == nil || o.Int("option_type") != 5 {
			continue
		}
		families := mofang.Obj(o["sub"])
		if families == nil {
			continue
		}
		keys := make([]string, 0, len(families))
		for k := range families {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, fam := range keys {
			fo := mofang.Obj(families[fam])
			for _, child := range fo.Rows("child", "children", "list") {
				co := mofang.Obj(child)
				if co == nil || !isFreeOption(co) {
					continue
				}
				id := co.Str("id")
				name := strings.TrimSpace(co.Str("version", "option_name", "name"))
				if !mofang.ValidID(id) || name == "" {
					continue
				}
				out = append(out, upstream.OSImage{
					ID:     id,
					Family: fam,
					Name:   mofang.Clean(name, 96),
				})
			}
		}
	}
	return out, nil
}
