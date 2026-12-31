package mofangfinance

import (
	"context"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

// The methods below expose member API capabilities that the provider-neutral
// contract does not model yet. A presentation layer can call them directly.

// Balance returns the account balance in minor currency units.
func (a *Adapter) Balance(ctx context.Context, accountID string) (int64, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return 0, err
	}
	acc, err := c.Account(ctx)
	if err != nil {
		return 0, err
	}
	return acc.Balance, nil
}

// Groups lists upstream product groups.
func (a *Adapter) Groups(ctx context.Context, accountID string) ([]Group, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.Groups(ctx)
}

// Products lists upstream products with prices, options and stock.
func (a *Adapter) Products(ctx context.Context, accountID string) ([]Product, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.Products(ctx)
}

// ProductStocks refreshes stock and cost for the given product ids only.
func (a *Adapter) ProductStocks(ctx context.Context, accountID string, ids []string) ([]Offer, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.ProductStocks(ctx, ids)
}

// HostDetail reads one host with its live status, addresses and expiry.
func (a *Adapter) HostDetail(ctx context.Context, accountID, hostID string) (*Host, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.Host(ctx, hostID)
}

// HostIndex lists normalized statuses of every visible host.
func (a *Adapter) HostIndex(ctx context.Context, accountID string) (map[string]string, bool, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, false, err
	}
	return c.ListHostIDs(ctx)
}

// PowerStatus reads the live power state and its description.
func (a *Adapter) PowerStatus(ctx context.Context, accountID, hostID string) (string, string, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return "", "", err
	}
	return c.PowerDetail(ctx, hostID)
}

// VNC returns the console endpoint of a host.
func (a *Adapter) VNC(ctx context.Context, accountID, hostID string) (*VNCInfo, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.VNC(ctx, hostID)
}

// OSList lists reinstallable images.
func (a *Adapter) OSList(ctx context.Context, accountID, hostID string) ([]OS, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.OSList(ctx, hostID)
}

// ResetPassword changes the host password.
func (a *Adapter) ResetPassword(ctx context.Context, accountID, hostID, password string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.ResetPassword(ctx, hostID, password)
}

// MonitorChart returns metric points and the display unit of one chart.
func (a *Adapter) MonitorChart(ctx context.Context, accountID, hostID, metric string, start, end time.Time) ([]MetricPoint, string, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	return c.MonitorChart(ctx, hostID, metric, start, end)
}

// Logs returns the upstream product log of a host.
func (a *Adapter) Logs(ctx context.Context, accountID, hostID string) ([]HostLog, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.Logs(ctx, hostID)
}

// Rescue toggles the rescue system.
func (a *Adapter) Rescue(ctx context.Context, accountID, hostID string, enable bool, password string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.Rescue(ctx, hostID, enable, password)
}

// ISOs lists mountable images.
func (a *Adapter) ISOs(ctx context.Context, accountID, hostID string) ([]ISO, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.ISOs(ctx, hostID)
}

// MountISO mounts an image.
func (a *Adapter) MountISO(ctx context.Context, accountID, hostID, isoID string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.MountISO(ctx, hostID, isoID)
}

// SetBootOrder sets the boot device order.
func (a *Adapter) SetBootOrder(ctx context.Context, accountID, hostID, order string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.SetBootOrder(ctx, hostID, order)
}

// SystemState reads the live ISO and boot order.
func (a *Adapter) SystemState(ctx context.Context, accountID, hostID string) (*SystemState, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.SystemState(ctx, hostID)
}

// SecurityGroups lists security groups of a host.
func (a *Adapter) SecurityGroups(ctx context.Context, accountID, hostID string) ([]SecurityGroup, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.SecurityGroups(ctx, hostID)
}

// CreateSecurityGroup creates a group and returns its upstream id.
func (a *Adapter) CreateSecurityGroup(ctx context.Context, accountID, hostID string, g SecurityGroup) (string, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return "", err
	}
	return c.CreateSecurityGroup(ctx, hostID, g)
}

// DeleteSecurityGroup removes a group.
func (a *Adapter) DeleteSecurityGroup(ctx context.Context, accountID, hostID, groupID string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.DeleteSecurityGroup(ctx, hostID, groupID)
}

// SecurityRules lists the rules of one group.
func (a *Adapter) SecurityRules(ctx context.Context, accountID, hostID, groupID string) ([]SecurityRule, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return c.SecurityRules(ctx, hostID, groupID)
}

// CreateSecurityRule adds a rule and returns its upstream id.
func (a *Adapter) CreateSecurityRule(ctx context.Context, accountID, hostID, groupID string, r SecurityRule) (string, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return "", err
	}
	return c.CreateSecurityRule(ctx, hostID, groupID, r)
}

// DeleteSecurityRule removes a rule.
func (a *Adapter) DeleteSecurityRule(ctx context.Context, accountID, hostID, groupID, ruleID string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.DeleteSecurityRule(ctx, hostID, groupID, ruleID)
}

// AppliedSecurityGroup returns the group currently applied to a cloud host.
func (a *Adapter) AppliedSecurityGroup(ctx context.Context, accountID, hostID string) (string, error) {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return "", err
	}
	return c.AppliedSecurityGroup(ctx, hostID)
}

// ApplySecurityGroup binds an account level group to a cloud host.
func (a *Adapter) ApplySecurityGroup(ctx context.Context, accountID, hostID, groupID string) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.ApplySecurityGroup(ctx, hostID, groupID)
}

// Addon buys an upgrade for a host.
func (a *Adapter) Addon(ctx context.Context, accountID, hostID, kind string, qty int) error {
	c, err := a.open(ctx, accountID)
	if err != nil {
		return err
	}
	return c.Addon(ctx, hostID, kind, qty)
}

// ListCatalog maps the upstream catalog onto the provider-neutral snapshot.
func (a *Adapter) ListCatalog(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	products, err := c.Products(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(products))
	for _, p := range products {
		ids = append(ids, p.ID)
	}
	offers := map[string]Offer{}
	if len(ids) > 0 {
		list, err := c.ProductStocks(ctx, ids)
		if err == nil {
			for _, off := range list {
				offers[off.ID] = off
			}
		}
	}
	items := make([]upstream.CatalogItem, 0, len(products))
	seen := map[string]bool{}
	for _, p := range products {
		if !mofang.ValidID(p.ID) || seen[p.ID] || len(items) >= mofang.Limit {
			continue
		}
		seen[p.ID] = true
		item := upstream.CatalogItem{RemoteSKU: p.ID, Group: mofang.Clean(p.GroupName, 64), Name: mofang.Clean(p.Name, 96),
			Description: mofang.Clean(p.Description, 2048), CPU: p.CPU, MemoryMB: p.MemoryMB, DiskGB: p.DiskGB,
			BandwidthMbps: p.BandwidthMbps, IPCount: p.IPCount, Costs: map[string]string{}, Stock: p.Stock}
		for cycle, cents := range p.Prices {
			if key := mofang.Cycle(cycle); key != "" && cents > 0 {
				item.Costs[key] = strconv.FormatInt(cents, 10)
			}
		}
		for _, os := range p.OSList {
			if name := mofang.Clean(os.Name, 96); name != "" {
				item.Systems = append(item.Systems, name)
			}
		}
		if off, ok := offers[p.ID]; ok && off.Found {
			if off.Stock >= 0 {
				item.Stock = off.Stock
			}
			if off.Hidden {
				item.Stock = 0
			}
			for cycle, cents := range off.Prices {
				if key := mofang.Cycle(cycle); key != "" && cents > 0 {
					item.Costs[key] = strconv.FormatInt(cents, 10)
				}
			}
		}
		item.Available = item.Stock != 0 && len(item.Costs) > 0
		item.Group = c.scrubSecrets(item.Group)
		item.Name = c.scrubSecrets(item.Name)
		item.Description = c.scrubSecrets(item.Description)
		item.Region = c.scrubSecrets(item.Region)
		for i, sys := range item.Systems {
			item.Systems[i] = c.scrubSecrets(sys)
		}
		items = append(items, item)
	}
	return items, nil
}

// scrubSecrets removes the API secret and current session token from upstream
// text before it is stored in catalog snapshots or returned to callers.
func (c *Client) scrubSecrets(s string) string {
	if s == "" {
		return s
	}
	if secret := c.cred.Secret; secret != "" {
		s = strings.ReplaceAll(s, secret, "＊＊＊")
	}
	if c.sess != nil {
		c.sess.mu.Lock()
		jwt := c.sess.jwt
		c.sess.mu.Unlock()
		if jwt != "" {
			s = strings.ReplaceAll(s, jwt, "＊＊＊")
		}
	}
	return s
}
