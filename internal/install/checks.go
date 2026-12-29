package install

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"
)

const (
	Pass  = "pass"
	Warn  = "warn"
	Block = "block"
)

type Check struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Fix    string `json:"fix,omitempty"`
}

// Inspector only receives operator configuration, never fields from an HTTP body.
type Inspector struct {
	Store       Store
	Database    Database
	Origin      string
	BehindProxy bool
}

func (i Inspector) Run(ctx context.Context) []Check {
	architecture := Check{"runtime", "发行架构", Pass, runtime.GOOS + " / " + runtime.GOARCH + " · " + runtime.Version(), ""}
	address := Check{"origin", "站点外部地址", Pass, i.Origin, ""}
	proxy := Check{"proxy", "可信反向代理", Pass, "当前仅接受回环访问。", ""}
	if i.BehindProxy {
		proxy.Reason = "请求来自已授权的 HTTPS 反向代理。"
	}
	writable, space, atomic := dataChecks(i.Store.Data)
	return []Check{architecture, clockCheck(time.Now()), writable, space, atomic, i.Store.keyCheck(), i.Database.check(ctx), address, proxy}
}

func clockCheck(now time.Time) Check {
	c := Check{"clock", "系统时钟", Pass, now.UTC().Format(time.RFC3339), ""}
	if now.Year() < 2025 || now.Year() > 2100 {
		c.Status, c.Reason, c.Fix = Block, "系统日期超出合理范围。", "校准主机日期并启用时间同步，随后在本机重新签发安装码。"
	} else if !clockSynced() {
		c.Status, c.Fix = Warn, "请在主机确认时间同步服务已启用，避免安装会话提前过期。"
		c.Reason += " · 未确认时钟同步状态。"
	}
	return c
}

func dataChecks(dir string) (Check, Check, Check) {
	access := Check{"data", "数据目录读写", Block, "目录不存在、只读或服务账户无权访问。", "请创建独立数据目录，检查挂载是否可写，并授予服务账户读写和进入权限。"}
	disk := Check{"space", "剩余磁盘空间", Block, "无法读取数据卷容量。", "检查数据卷是否已挂载，并允许服务账户查询剩余容量。"}
	atomic := Check{"replace", "同卷原子替换", Block, "未能在数据目录内完成临时文件替换。", "请使用支持同卷原子重命名的可写本地文件系统，并检查删除和重命名权限。"}
	if !directory(dir) {
		return access, disk, atomic
	}
	if free, err := diskFree(dir); err == nil {
		disk.Reason = fmt.Sprintf("可用空间 %.2f GiB", float64(free)/(1<<30))
		switch {
		case free < 64<<20:
			disk.Fix = "可用空间不足 64 MiB，请清理或扩容数据卷。"
		case free < 1<<30:
			disk.Status, disk.Fix = Warn, "可用空间不足 1 GiB，请为后续数据预留容量。"
		default:
			disk.Status, disk.Fix = Pass, ""
		}
	}
	f, err := os.Open(dir)
	if err != nil {
		return access, disk, atomic
	}
	_, err = f.ReadDir(1)
	f.Close()
	if (err != nil && err != io.EOF) || !writableMode(dir) {
		return access, disk, atomic
	}
	a, err := os.CreateTemp(dir, ".ds-check-*")
	if err != nil {
		return access, disk, atomic
	}
	defer os.Remove(a.Name())
	_, writeErr := a.WriteString("probe")
	closeErr := a.Close()
	if writeErr != nil || closeErr != nil {
		return access, disk, atomic
	}
	access.Status, access.Reason, access.Fix = Pass, "服务账户可以读取目录并写入临时文件。", ""
	b, err := os.CreateTemp(dir, ".ds-check-*")
	if err != nil {
		return access, disk, atomic
	}
	defer os.Remove(b.Name())
	if b.Close() != nil || replace(a.Name(), b.Name()) != nil {
		return access, disk, atomic
	}
	if data, err := os.ReadFile(b.Name()); err == nil && string(data) == "probe" {
		atomic.Status, atomic.Reason, atomic.Fix = Pass, "同一数据卷内的文件替换和回读成功。", ""
	}
	return access, disk, atomic
}

func (s Store) keyCheck() Check {
	c := Check{"rootKey", "根密钥文件", Block, "密钥不可读、权限过宽或与站点不匹配。", "挂载初始化时的原始密钥，仅允许服务账户读取。Linux 使用 0400 或 0600，Windows 检查专用账户 ACL。"}
	key, err := readPrivate(s.KeyFile)
	r, stateErr := s.load()
	if err == nil && stateErr == nil && len(key) == 32 && digest(key) == r.KeyDigest {
		c.Status, c.Reason, c.Fix = Pass, "密钥可读，权限和站点指纹匹配。", ""
	}
	return c
}
