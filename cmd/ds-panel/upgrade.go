package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"ds-panel/internal/buildinfo"
	"ds-panel/internal/install"
	"ds-panel/internal/upgrade"
)

func runVersion(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("version", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "output JSON format")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ds-panel version [--json]")
	}
	info := buildinfo.Current()
	if *asJSON {
		enc := json.NewEncoder(stdout)
		return enc.Encode(info)
	}
	_, err := fmt.Fprintln(stdout, info.String())
	return err
}

func runUpgrade(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dataDir := flags.String("data", env("DATA_DIR", "data"), "site data directory")
	keyFile := flags.String("key-file", env("KEY_FILE", "secrets/root.key"), "site root key file")
	backupDir := flags.String("backup-dir", env("UPGRADE_BACKUP_DIR", ""), "backup archive output directory outside data dir")
	checkOnly := flags.Bool("check", false, "check for available updates without installing")
	targetVersion := flags.String("version", "", "target version tag (default: latest in channel)")
	allowDowngrade := flags.Bool("allow-downgrade", false, "allow downgrading to an older version")
	yes := flags.Bool("yes", false, "skip confirmation prompt")
	channel := flags.String("channel", "", "override update channel (stable or prerelease)")
	sourceURL := flags.String("source", "", "override update source URL")
	extraPubKey := flags.String("public-key", "", "additional trusted Ed25519 public key (base64)")
	passFile := flags.String("passphrase-file", firstEnv("DS_BACKUP_PASSPHRASE_FILE", "BACKUP_PASSPHRASE_FILE"), "backup passphrase file")
	bkpKeyFile := flags.String("backup-key-file", firstEnv("DS_BACKUP_KEY_FILE", "BACKUP_KEY_FILE"), "backup encryption key file")
	applyHelper := flags.Bool("apply", false, "internal: execute upgrade from job file")
	jobFile := flags.String("job-file", "", "internal: path to upgrade job specification file")

	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ds-panel upgrade [--check] [--version <ver>] [--allow-downgrade] [--yes] [--data <dir>] [--key-file <file>]")
	}

	if *applyHelper {
		if strings.TrimSpace(*jobFile) == "" {
			return errors.New("--apply requires --job-file")
		}
		spec, err := upgrade.ReadJobSpec(*jobFile)
		if err != nil {
			return fmt.Errorf("read upgrade job: %w", err)
		}
		mgr := upgrade.ManagerFromJobSpec(spec, *jobFile)
		if spec.Action == "rollback" {
			_, err = mgr.Rollback(ctx, upgrade.RollbackRequest{
				Force:      spec.Force,
				ActorID:    spec.ActorID,
				ActorEmail: spec.ActorEmail,
				JobID:      spec.JobID,
			})
			return err
		}
		_, err = mgr.Apply(ctx, upgrade.ApplyRequest{
			TargetVersion:  spec.TargetVersion,
			AllowDowngrade: spec.AllowDowngrade,
			ActorID:        spec.ActorID,
			ActorEmail:     spec.ActorEmail,
			JobID:          spec.JobID,
		})
		return err
	}

	store := install.Store{Data: *dataDir, KeyFile: *keyFile}
	cfg := upgrade.ConfigFromEnv(store, "", nil)
	if *backupDir != "" {
		cfg.BackupDir = *backupDir
	}
	if *passFile != "" {
		cfg.BackupPassphraseFile = *passFile
	}
	if *bkpKeyFile != "" {
		cfg.BackupKeyFile = *bkpKeyFile
	}
	if *extraPubKey != "" {
		cfg.EnvPublicKeys = append(cfg.EnvPublicKeys, *extraPubKey)
	}
	// Attach running server metadata when CLI is invoked alongside a live service.
	cfg.ServerPID = 0
	if meta, ok := upgrade.ReadServerMeta(store.Data); ok {
		cfg.ServerPID = meta.PID
		cfg.ServerBootID = meta.BootID
		cfg.ServerArgs = meta.Args
		cfg.ServerLaunchArgs = meta.LaunchArgs
		cfg.ServerWorkDir = meta.WorkDir
		cfg.ReadyzURL = meta.ReadyzURL
		if cfg.DeployModeOverride == "" && meta.DeployMode != "" {
			cfg.DeployModeOverride = meta.DeployMode
		}
	}
	if *channel != "" {
		cfg.DefaultChannel = *channel
	}
	if *sourceURL != "" {
		cfg.DefaultSourceURL = *sourceURL
	}
	// CLI explicit check should ignore cooldown when operator runs it manually.
	cfg.MinCheckInterval = -1

	mgr := upgrade.NewManager(cfg)
	if *channel != "" || *sourceURL != "" {
		s := mgr.LoadSettings()
		if *channel != "" {
			s.Channel = *channel
		}
		if *sourceURL != "" {
			s.SourceURL = *sourceURL
		}
		if _, err := mgr.SaveSettings(s); err != nil {
			return fmt.Errorf("invalid upgrade settings: %w", err)
		}
	}

	if *checkOnly {
		info := mgr.CurrentBuildInfo()
		rt := mgr.RuntimeInfo()
		res, err := mgr.Check(ctx, true)
		if err != nil {
			return fmt.Errorf("检查更新失败: %w", err)
		}
		fmt.Fprintf(stdout, "当前版本: %s (commit: %s, built: %s)\n", info.Version, info.Commit, info.BuildTime)
		fmt.Fprintf(stdout, "部署方式: %s (%s/%s)\n", rt.DeployMode, info.OS, info.Arch)
		if res.Disabled {
			fmt.Fprintln(stdout, "在线更新检查已关闭。")
			return nil
		}
		if res.Latest == nil {
			fmt.Fprintln(stdout, "当前渠道暂无可用版本。")
			return nil
		}
		fmt.Fprintf(stdout, "最新版本: %s (发布时间: %s)\n", res.Latest.Tag, res.Latest.PublishedAt.Format("2006-01-02 15:04:05Z"))
		if res.HasUpdate {
			fmt.Fprintln(stdout, "状态: 发现新版本，可执行 ds-panel upgrade 升级。")
		} else {
			fmt.Fprintln(stdout, "状态: 已是最新版本。")
		}
		if !rt.CanSelfUpgrade && rt.ManualGuidance != "" {
			fmt.Fprintf(stdout, "提示: %s\n", rt.ManualGuidance)
		}
		return nil
	}

	rt := mgr.RuntimeInfo()
	if !rt.CanSelfUpgrade {
		if rt.ManualGuidance != "" {
			return fmt.Errorf("无法自动升级 (%s): %s", rt.BlockReason, rt.ManualGuidance)
		}
		return fmt.Errorf("无法自动升级: %s", rt.BlockReason)
	}

	target := strings.TrimSpace(*targetVersion)
	if target == "" {
		res, err := mgr.Check(ctx, true)
		if err != nil {
			return fmt.Errorf("检查更新失败: %w", err)
		}
		if res.Latest == nil {
			return errors.New("未找到可用发布版本")
		}
		target = res.Latest.Tag
	}
	isDowngrade, err := upgrade.CheckUpgradeOrder(mgr.CurrentBuildInfo().Version, target, *allowDowngrade)
	if err != nil {
		if errors.Is(err, upgrade.ErrDowngradeNotAllowed) {
			return fmt.Errorf("目标版本 %s 低于当前版本 %s；如确需降级请显式传入 --allow-downgrade", target, mgr.CurrentBuildInfo().Version)
		}
		if errors.Is(err, upgrade.ErrAlreadyInstalled) {
			return fmt.Errorf("当前已是目标版本 %s", target)
		}
		return err
	}

	if !*yes {
		if isDowngrade {
			fmt.Fprintf(stdout, "警告：即将降级 %s -> %s，请确认数据库结构兼容！\n", mgr.CurrentBuildInfo().Version, target)
		} else {
			fmt.Fprintf(stdout, "即将升级 DS-Panel: %s -> %s\n", mgr.CurrentBuildInfo().Version, target)
		}
		if !confirmCLI(stdout, "确认继续执行？[y/N]: ") {
			return errors.New("已取消升级（非交互模式请传入 --yes）")
		}
	}

	st, err := mgr.Apply(ctx, upgrade.ApplyRequest{
		TargetVersion:  target,
		AllowDowngrade: *allowDowngrade,
		ActorEmail:     "cli",
	})
	if st != nil {
		for _, l := range st.Logs {
			fmt.Fprintf(stdout, "[%s] %s\n", l.Step, l.Message)
		}
		if st.BackupArchive != "" {
			fmt.Fprintf(stdout, "升级前加密备份: %s\n", st.BackupArchive)
		}
		if st.Guidance != "" {
			fmt.Fprintf(stdout, "指引: %s\n", st.Guidance)
		}
	}
	if err != nil {
		return fmt.Errorf("升级未完成: %w", err)
	}
	if st != nil && st.State == "migration_required" {
		fmt.Fprintln(stdout, "新版本已启动但需要执行数据库迁移，请按上述指引运行 ds-panel migrate。")
		return nil
	}
	fmt.Fprintf(stdout, "升级完成: %s -> %s\n", mgr.CurrentBuildInfo().Version, target)
	return nil
}

func runRollback(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("rollback", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dataDir := flags.String("data", env("DATA_DIR", "data"), "site data directory")
	keyFile := flags.String("key-file", env("KEY_FILE", "secrets/root.key"), "site root key file")
	yes := flags.Bool("yes", false, "skip confirmation prompt")
	force := flags.Bool("force", false, "force binary rollback even if database schema advanced")

	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ds-panel rollback [--data <dir>] [--key-file <file>] [--yes] [--force]")
	}

	store := install.Store{Data: *dataDir, KeyFile: *keyFile}
	cfg := upgrade.ConfigFromEnv(store, "", nil)
	cfg.ServerPID = 0
	if meta, ok := upgrade.ReadServerMeta(store.Data); ok {
		cfg.ServerPID = meta.PID
		cfg.ServerBootID = meta.BootID
		cfg.ServerArgs = meta.Args
		cfg.ServerLaunchArgs = meta.LaunchArgs
		cfg.ServerWorkDir = meta.WorkDir
		cfg.ReadyzURL = meta.ReadyzURL
		if cfg.DeployModeOverride == "" && meta.DeployMode != "" {
			cfg.DeployModeOverride = meta.DeployMode
		}
	}

	mgr := upgrade.NewManager(cfg)
	rb, ok := mgr.LoadRollbackInfo()
	if !ok {
		return errors.New("未找到可回滚的上一版本记录")
	}

	if !*yes {
		fmt.Fprintf(stdout, "即将回滚 DS-Panel: %s -> %s\n", mgr.CurrentBuildInfo().Version, rb.PreviousVersion)
		if !confirmCLI(stdout, "确认继续回滚？[y/N]: ") {
			return errors.New("已取消回滚（非交互模式请传入 --yes）")
		}
	}

	st, err := mgr.Rollback(ctx, upgrade.RollbackRequest{
		Force:      *force,
		ActorEmail: "cli",
	})
	if st != nil {
		for _, l := range st.Logs {
			fmt.Fprintf(stdout, "[%s] %s\n", l.Step, l.Message)
		}
		if st.Guidance != "" {
			fmt.Fprintf(stdout, "指引: %s\n", st.Guidance)
		}
	}
	if err != nil {
		return fmt.Errorf("回滚失败: %w", err)
	}
	fmt.Fprintf(stdout, "回滚完成: 已恢复至 %s\n", rb.PreviousVersion)
	return nil
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func confirmCLI(stdout io.Writer, prompt string) bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	fmt.Fprint(stdout, prompt)
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}
